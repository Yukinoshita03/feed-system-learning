package video_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"feed-system-learning/internal/video"

	"gorm.io/gorm"
)

func rawCounter(t *testing.T, f *likeFixture, id uint) video.VideoCounter {
	t.Helper()
	var counter video.VideoCounter
	if err := f.db.Where("video_id = ?", id).First(&counter).Error; err != nil {
		t.Fatal(err)
	}
	return counter
}

func TestCounterRequestsUpdateProjectionSynchronously(t *testing.T) {
	f := newLikeFixture(t)
	item := f.publish(t)
	ctx := context.Background()

	liked, err := f.service.Like(ctx, item.ID, f.accounts[1].ID)
	if err != nil || !liked.Changed {
		t.Fatalf("like result=%+v err=%v", liked, err)
	}
	favorite, err := video.NewFavoriteRepository(f.db, f.videos).SetFavorited(ctx, item.ID, f.accounts[2].ID, true)
	if err != nil || !favorite.Changed {
		t.Fatalf("favorite result=%+v err=%v", favorite, err)
	}
	comment := video.Comment{VideoID: item.ID, AuthorID: f.accounts[3].ID, Content: "同步计数"}
	if err := video.NewCommentRepository(f.db, f.videos).Create(ctx, &comment); err != nil {
		t.Fatal(err)
	}
	got := rawCounter(t, f, item.ID)
	if got.LikesCount != 1 || got.FavoritesCount != 1 || got.CommentsCount != 1 {
		t.Fatalf("请求返回后计数=%+v，want likes/favorites/comments=1/1/1", got)
	}

	if _, err := f.service.Unlike(ctx, item.ID, f.accounts[1].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := video.NewFavoriteRepository(f.db, f.videos).SetFavorited(ctx, item.ID, f.accounts[2].ID, false); err != nil {
		t.Fatal(err)
	}
	got = rawCounter(t, f, item.ID)
	if got.LikesCount != 0 || got.FavoritesCount != 0 || got.CommentsCount != 1 {
		t.Fatalf("撤销互动后计数=%+v，want 0/0/1", got)
	}
}

func TestCounterConcurrentProjectionUpdatesAreExact(t *testing.T) {
	f := newLikeFixture(t)
	item := f.publish(t)
	runLikeWorkers(t, 12, func(ctx context.Context, index int) error {
		_, err := f.service.Like(ctx, item.ID, f.accounts[index+1].ID)
		return err
	})
	got := rawCounter(t, f, item.ID)
	if got.LikesCount != 12 {
		t.Fatalf("并发点赞后计数=%d，want=12", got.LikesCount)
	}
	runLikeWorkers(t, 12, func(ctx context.Context, index int) error {
		_, err := f.service.Unlike(ctx, item.ID, f.accounts[index+1].ID)
		return err
	})
	if got := rawCounter(t, f, item.ID).LikesCount; got != 0 {
		t.Fatalf("并发取消点赞后计数=%d，want=0", got)
	}
}

func TestCounterFailureRollsBackInteractionAndProjection(t *testing.T) {
	f := newLikeFixture(t)
	item := f.publish(t)
	injected := errors.New("注入计数写入失败")
	name := fmt.Sprintf("counter:update-failure-%d", item.ID)
	if err := f.db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "video_counters" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Update().Remove(name) })

	_, err := f.service.Like(context.Background(), item.ID, f.accounts[1].ID)
	if !errors.Is(err, injected) {
		t.Fatalf("error=%v, want injected counter failure", err)
	}
	var likes int64
	if err := f.db.Model(&video.Like{}).Where("video_id = ?", item.ID).Count(&likes).Error; err != nil {
		t.Fatal(err)
	}
	if likes != 0 || rawCounter(t, f, item.ID).LikesCount != 0 || f.countNotificationsFor(t, item.ID) != 0 {
		t.Fatalf("失败事务留下了互动、计数或通知：likes=%d counter=%+v notifications=%d", likes, rawCounter(t, f, item.ID), f.countNotificationsFor(t, item.ID))
	}
}

func TestCounterMissingProjectionRollsBackInteraction(t *testing.T) {
	f := newLikeFixture(t)
	item := f.publish(t)
	if err := f.db.Where("video_id = ?", item.ID).Delete(&video.VideoCounter{}).Error; err != nil {
		t.Fatal(err)
	}
	_, err := f.service.Like(context.Background(), item.ID, f.accounts[1].ID)
	if err == nil {
		t.Fatal("现存视频缺失投影时点赞不应该成功")
	}
	var likes int64
	if err := f.db.Model(&video.Like{}).Where("video_id = ?", item.ID).Count(&likes).Error; err != nil {
		t.Fatal(err)
	}
	if likes != 0 {
		t.Fatalf("计数投影缺失时点赞关系未回滚：likes=%d", likes)
	}
}

func TestCounterOfflineBackfillProtectsLegacyDatabase(t *testing.T) {
	f := newLikeFixture(t)
	item := f.publish(t)
	ctx := context.Background()
	repo := video.NewCounterRepository(f.db)

	// Never replace pre-existing legacy or migration tables in a shared test database.
	if f.db.Migrator().HasTable("notification_outbox") || f.db.Migrator().HasTable("counter_migration_states") {
		t.Skip("迁移测试需要没有旧 Outbox 和迁移标记的专用数据库")
	}
	if err := f.db.Exec(`CREATE TABLE notification_outbox (
		id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
		event_key VARCHAR(96) NOT NULL,
		event_type VARCHAR(96) NOT NULL,
		payload JSON NOT NULL,
		published_at DATETIME(3) NULL,
		claim_token VARCHAR(96) NOT NULL DEFAULT '',
		claimed_until DATETIME(3) NULL,
		UNIQUE KEY uq_legacy_event_key (event_key)
	) ENGINE=InnoDB`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.db.Exec("DROP TABLE IF EXISTS notification_outbox").Error; err != nil {
			t.Error(err)
		}
		if err := f.db.Exec("DROP TABLE IF EXISTS counter_migration_states").Error; err != nil {
			t.Error(err)
		}
	})
	if err := repo.CheckReady(ctx); err == nil {
		t.Fatal("旧版 outbox 存在且未完成回填时不应通过启动检查")
	}

	if err := f.db.Create(&video.Like{VideoID: item.ID, AccountID: f.accounts[1].ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&video.Favorite{VideoID: item.ID, AccountID: f.accounts[2].ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&video.Comment{VideoID: item.ID, AuthorID: f.accounts[3].ID, Content: "有效评论"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Create(&video.Comment{VideoID: item.ID, AuthorID: f.accounts[4].ID, Content: "已删除评论", IsDeleted: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.BackfillOffline(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.CheckReady(ctx); err != nil {
		t.Fatalf("离线回填后仍未通过启动检查：%v", err)
	}
	got := rawCounter(t, f, item.ID)
	if got.LikesCount != 1 || got.FavoritesCount != 1 || got.CommentsCount != 1 {
		t.Fatalf("回填计数=%+v，want 1/1/1（不计已删除评论）", got)
	}

	// 回填可重复执行，结果始终来自事实表；后续同步取消点赞也能正常更新。
	if _, err := f.service.Unlike(ctx, item.ID, f.accounts[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.BackfillOffline(ctx); err != nil {
		t.Fatal(err)
	}
	if got := rawCounter(t, f, item.ID); got.LikesCount != 0 {
		t.Fatalf("重复回填未收敛到事实表：%+v", got)
	}
}
