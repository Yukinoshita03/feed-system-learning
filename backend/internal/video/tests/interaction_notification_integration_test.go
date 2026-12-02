package video_test

import (
	"context"
	"fmt"
	"testing"

	"feed-system-learning/internal/notification"
	"feed-system-learning/internal/video"
)

// 互动事实、展示计数和通知都在同一数据库事务中提交；通知不再经过
// notification_outbox 或 RabbitMQ，因此这些测试直接检查提交后的通知行。
func TestCommentWritesNotificationImmediately(t *testing.T) {
	f := newLikeFixture(t)
	t.Cleanup(cleanupInteractions(t, f))
	item := f.publish(t)
	actor := f.accounts[1].ID
	ctx := context.Background()

	comments := video.NewCommentRepository(f.db, f.videos)
	if err := comments.Create(ctx, &video.Comment{VideoID: item.ID, AuthorID: actor, Content: "第一条评论"}); err != nil {
		t.Fatal(err)
	}

	var saved video.Comment
	if err := f.db.Where("video_id = ? AND author_id = ?", item.ID, actor).Take(&saved).Error; err != nil {
		t.Fatal(err)
	}
	var message notification.Notification
	if err := f.db.Where("event_key = ?", fmt.Sprintf("comment:%d", saved.ID)).Take(&message).Error; err != nil {
		t.Fatal(err)
	}
	if message.Kind != notification.Comment || message.ReceiverID != item.AuthorID ||
		message.ActorID != actor || message.VideoID != item.ID || message.Content != "评论了你的视频" {
		t.Fatalf("notification=%+v", message)
	}
	if got := f.countNotificationsFor(t, item.ID); got != 1 {
		t.Fatalf("notifications=%d, want=1", got)
	}
}

func TestFavoriteWritesNotificationImmediately(t *testing.T) {
	f := newLikeFixture(t)
	t.Cleanup(cleanupInteractions(t, f))
	item := f.publish(t)
	actor := f.accounts[1].ID
	ctx := context.Background()
	favorites := video.NewFavoriteRepository(f.db, f.videos)

	if _, err := favorites.SetFavorited(ctx, item.ID, actor, true); err != nil {
		t.Fatal(err)
	}
	var saved video.Favorite
	if err := f.db.Where("video_id = ? AND account_id = ?", item.ID, actor).Take(&saved).Error; err != nil {
		t.Fatal(err)
	}
	var message notification.Notification
	if err := f.db.Where("event_key = ?", fmt.Sprintf("favorite:%d", saved.ID)).Take(&message).Error; err != nil {
		t.Fatal(err)
	}
	if message.Kind != notification.Favorite || message.ReceiverID != item.AuthorID ||
		message.ActorID != actor || message.VideoID != item.ID || message.Content != "收藏了你的视频" {
		t.Fatalf("notification=%+v", message)
	}

	// 取消后重新收藏会产生新的事实 ID 和新的幂等键。
	if _, err := favorites.SetFavorited(ctx, item.ID, actor, false); err != nil {
		t.Fatal(err)
	}
	if _, err := favorites.SetFavorited(ctx, item.ID, actor, true); err != nil {
		t.Fatal(err)
	}
	if got := f.countNotificationsFor(t, item.ID); got != 2 {
		t.Fatalf("notifications after re-favorite=%d, want=2", got)
	}
}

func TestSelfInteractionSkipsNotification(t *testing.T) {
	f := newLikeFixture(t)
	t.Cleanup(cleanupInteractions(t, f))
	item := f.publish(t)
	author := item.AuthorID
	ctx := context.Background()

	if err := video.NewCommentRepository(f.db, f.videos).Create(ctx, &video.Comment{
		VideoID: item.ID, AuthorID: author, Content: "自己评论自己",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := video.NewFavoriteRepository(f.db, f.videos).SetFavorited(ctx, item.ID, author, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Like(ctx, item.ID, author); err != nil {
		t.Fatal(err)
	}
	if got := f.countNotificationsFor(t, item.ID); got != 0 {
		t.Fatalf("notifications=%d, want=0 for self interactions", got)
	}
}

// cleanupInteractions 必须在 likeFixture 自己的清理之前执行（t.Cleanup 是后进先出），
// 否则视频行先被删掉，互动记录就变成孤儿了。
func cleanupInteractions(t *testing.T, f *likeFixture) func() {
	return func() {
		videoIDs := make([]uint, 0, len(f.items))
		for _, item := range f.items {
			videoIDs = append(videoIDs, item.ID)
		}
		if len(videoIDs) == 0 {
			return
		}
		if err := f.db.Where("video_id IN ?", videoIDs).Delete(&video.Comment{}).Error; err != nil {
			t.Error(err)
		}
		if err := f.db.Where("video_id IN ?", videoIDs).Delete(&video.Favorite{}).Error; err != nil {
			t.Error(err)
		}
		if err := f.db.Where("video_id IN ?", videoIDs).Delete(&notification.Notification{}).Error; err != nil {
			t.Error(err)
		}
	}
}
