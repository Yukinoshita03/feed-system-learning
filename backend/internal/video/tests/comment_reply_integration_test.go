package video_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"feed-system-learning/internal/dbtest"
	"feed-system-learning/internal/feed"
	"feed-system-learning/internal/video"

	"gorm.io/gorm"
)

func TestCommentRepliesCounterAndOfflineBackfill(t *testing.T) {
	f := newLikeFixture(t)
	t.Cleanup(cleanupInteractions(t, f))
	item := f.publish(t)
	ctx := context.Background()
	comments := video.NewCommentRepository(f.db, f.videos)
	counters := video.NewCounterRepository(f.db)

	root := video.Comment{VideoID: item.ID, AuthorID: f.accounts[1].ID, Content: "一级评论"}
	if err := comments.Create(ctx, &root); err != nil {
		t.Fatal(err)
	}
	reply := video.Comment{VideoID: item.ID, AuthorID: f.accounts[2].ID, Content: "回复一级", ReplyToID: &root.ID}
	if err := comments.Create(ctx, &reply); err != nil {
		t.Fatal(err)
	}
	nested := video.Comment{VideoID: item.ID, AuthorID: f.accounts[0].ID, Content: "回复另一条回复", ReplyToID: &reply.ID}
	if err := comments.Create(ctx, &nested); err != nil {
		t.Fatal(err)
	}
	if got := rawCounter(t, f, item.ID).CommentsCount; got != 3 {
		t.Fatalf("一级评论和回复总数=%d，want 3", got)
	}
	if changed, err := comments.Delete(ctx, root.ID, root.AuthorID); err != nil || !changed {
		t.Fatalf("删除一级评论：changed=%v err=%v", changed, err)
	}
	if got := rawCounter(t, f, item.ID).CommentsCount; got != 2 {
		t.Fatalf("删除一级评论后总数=%d，want 2", got)
	}
	if err := f.db.Model(&video.VideoCounter{}).Where("video_id = ?", item.ID).
		Update("comments_count", 99).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := counters.BackfillOffline(ctx); err != nil {
			t.Fatal(err)
		}
		if got := rawCounter(t, f, item.ID).CommentsCount; got != 2 {
			t.Fatalf("离线回填第 %d 次后总数=%d，want 2（不计已删除评论）", i+1, got)
		}
	}
}

func TestCommentReplyBucketExcludesDeletedRows(t *testing.T) {
	f := newLikeFixture(t)
	t.Cleanup(cleanupInteractions(t, f))
	dbtest.Migrate(t, f.db, &video.InteractionHourly{})
	item := f.publish(t)
	t.Cleanup(func() {
		if err := f.db.Where("video_id = ?", item.ID).Delete(&video.InteractionHourly{}).Error; err != nil {
			t.Error(err)
		}
	})
	ctx := context.Background()
	comments := video.NewCommentRepository(f.db, f.videos)
	filler := feed.NewBucketFiller(f.db)
	at := time.Now().Truncate(time.Hour).Add(-time.Hour + 10*time.Minute)
	root := video.Comment{VideoID: item.ID, AuthorID: f.accounts[1].ID, Content: "一级评论", CreatedAt: at}
	if err := comments.Create(ctx, &root); err != nil {
		t.Fatal(err)
	}
	reply := video.Comment{VideoID: item.ID, AuthorID: f.accounts[2].ID, Content: "回复", ReplyToID: &root.ID, CreatedAt: at}
	if err := comments.Create(ctx, &reply); err != nil {
		t.Fatal(err)
	}
	checkBucket := func(want int64) {
		t.Helper()
		if err := filler.Fill(ctx); err != nil {
			t.Fatal(err)
		}
		var bucket video.InteractionHourly
		if err := f.db.Where("video_id = ? AND kind = ?", item.ID, video.KindComment).Take(&bucket).Error; err != nil {
			t.Fatal(err)
		}
		if bucket.Count != want {
			t.Fatalf("评论小时桶=%d，want %d", bucket.Count, want)
		}
	}
	checkBucket(2)
	if _, err := comments.Delete(ctx, root.ID, root.AuthorID); err != nil {
		t.Fatal(err)
	}
	checkBucket(1)
	if _, err := comments.Delete(ctx, reply.ID, reply.AuthorID); err != nil {
		t.Fatal(err)
	}
	// 全部删除后仍要覆盖旧桶为 0，不能留下旧的热度。
	checkBucket(0)
}

func TestCommentReplyAndDeleteRollBackOnWriteFailure(t *testing.T) {
	f := newLikeFixture(t)
	t.Cleanup(cleanupInteractions(t, f))
	item := f.publish(t)
	ctx := context.Background()
	comments := video.NewCommentRepository(f.db, f.videos)
	root := video.Comment{VideoID: item.ID, AuthorID: item.AuthorID, Content: "原始评论"}
	if err := comments.Create(ctx, &root); err != nil {
		t.Fatal(err)
	}

	injected := errors.New("notification 写入失败")
	name := "comment-reply:fail-notification"
	if err := f.db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "notifications" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Create().Remove(name) })

	reply := video.Comment{VideoID: item.ID, AuthorID: f.accounts[1].ID, Content: "回滚回复", ReplyToID: &root.ID}
	if err := comments.Create(ctx, &reply); !errors.Is(err, injected) {
		t.Fatalf("通知事件写入失败应回滚回复：%v", err)
	}
	var replies int64
	if err := f.db.Model(&video.Comment{}).Where("root_id = ?", root.ID).Count(&replies).Error; err != nil {
		t.Fatal(err)
	}
	if replies != 0 || rawCounter(t, f, item.ID).CommentsCount != 1 {
		t.Fatalf("回复或计数未回滚：replies=%d counter=%+v", replies, rawCounter(t, f, item.ID))
	}

	_ = f.db.Callback().Create().Remove(name)
	updateName := "comment-reply:fail-counter"
	if err := f.db.Callback().Update().Before("gorm:update").Register(updateName, func(tx *gorm.DB) {
		if tx.Statement.Table == "video_counters" {
			tx.AddError(injected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Update().Remove(updateName) })
	if _, err := comments.Delete(ctx, root.ID, root.AuthorID); !errors.Is(err, injected) {
		t.Fatalf("计数更新失败应回滚删除：%v", err)
	}
	var saved video.Comment
	if err := f.db.First(&saved, root.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.IsDeleted || saved.Content != root.Content || rawCounter(t, f, item.ID).CommentsCount != 1 {
		t.Fatalf("删除或计数未回滚：comment=%+v counter=%+v", saved, rawCounter(t, f, item.ID))
	}
}
