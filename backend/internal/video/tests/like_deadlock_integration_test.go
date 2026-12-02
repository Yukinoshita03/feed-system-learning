package video_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"feed-system-learning/internal/notification"
	"feed-system-learning/internal/video"

	driver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

func TestLikeRetriesRolledBackDeadlockWithoutDuplicateEvents(t *testing.T) {
	f := newLikeFixture(t)
	item := f.publish(t)
	var attempts atomic.Int32
	name := "like:inject-deadlock-after-notification"
	if err := f.db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "notifications" && attempts.Add(1) <= 2 {
			tx.AddError(&driver.MySQLError{Number: 1213, Message: "injected deadlock"})
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Create().Remove(name) })

	actor := f.accounts[1].ID
	result, err := f.service.Like(context.Background(), item.ID, actor)
	if err != nil || !result.Changed || !result.IsLiked || attempts.Load() != 3 {
		t.Fatalf("重试结果=%+v err=%v attempts=%d，want 成功并执行 3 次", result, err, attempts.Load())
	}
	var saved video.Like
	if err := f.db.Where("video_id = ? AND account_id = ?", item.ID, actor).Take(&saved).Error; err != nil {
		t.Fatal(err)
	}
	if got := f.countNotificationsFor(t, item.ID); got != 1 {
		t.Fatalf("重试后通知=%d，want=1", got)
	}
	var messageKey string
	if err := f.db.Model(&notification.Notification{}).Where("video_id = ?", item.ID).Pluck("event_key", &messageKey).Error; err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("like:%d", saved.ID); messageKey != want {
		t.Fatalf("通知应指向实际提交的点赞：event_key=%q want=%q", messageKey, want)
	}
	f.assertCount(t, item.ID, 1)
	duplicate, err := f.service.Like(context.Background(), item.ID, actor)
	if err != nil || duplicate.Changed || !duplicate.IsLiked || f.countNotificationsFor(t, item.ID) != 1 {
		t.Fatalf("重复点赞不应产生新通知：result=%+v err=%v", duplicate, err)
	}
}

func TestUnlikeRetriesRolledBackDeadlockWithoutDuplicateEvents(t *testing.T) {
	f := newLikeFixture(t)
	item := f.publish(t)
	ctx := context.Background()
	actor := f.accounts[1].ID
	if _, err := f.service.Like(ctx, item.ID, actor); err != nil {
		t.Fatal(err)
	}
	f.assertCount(t, item.ID, 1)

	var attempts atomic.Int32
	name := "unlike:inject-deadlock-after-counter"
	if err := f.db.Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table == "video_counters" && attempts.Add(1) <= 2 {
			tx.AddError(&driver.MySQLError{Number: 1213, Message: "injected deadlock"})
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.db.Callback().Update().Remove(name) })

	result, err := f.service.Unlike(ctx, item.ID, actor)
	if err != nil || !result.Changed || result.IsLiked || attempts.Load() != 3 {
		t.Fatalf("取消点赞重试结果=%+v err=%v attempts=%d，want 成功并执行 3 次", result, err, attempts.Load())
	}
	if f.countNotificationsFor(t, item.ID) != 1 {
		t.Fatalf("取消点赞不应新增通知：notifications=%d", f.countNotificationsFor(t, item.ID))
	}
	f.assertCount(t, item.ID, 0)
	f.assertCount(t, item.ID, 0)
}

func TestLikeDeadlockRetryIsBoundedAndCancellationAware(t *testing.T) {
	for _, test := range []struct {
		name       string
		injected   error
		cancel     bool
		wantCalls  int32
		wantCancel bool
	}{
		{name: "deadlock retries exhausted", injected: &driver.MySQLError{Number: 1213, Message: "injected deadlock"}, wantCalls: 4},
		{name: "other errors are not retried", injected: errors.New("injected failure"), wantCalls: 1},
		{name: "cancellation stops retry", injected: &driver.MySQLError{Number: 1213, Message: "injected deadlock"}, cancel: true, wantCalls: 1, wantCancel: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newLikeFixture(t)
			item := f.publish(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var attempts atomic.Int32
			name := "like:inject-retry-error"
			if err := f.db.Callback().Create().Before("gorm:create").Register(name, func(tx *gorm.DB) {
				if tx.Statement.Table == "likes" {
					attempts.Add(1)
					tx.AddError(test.injected)
					if test.cancel {
						cancel()
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.db.Callback().Create().Remove(name) })
			_, err := f.service.Like(ctx, item.ID, f.accounts[1].ID)
			want := test.injected
			if test.wantCancel {
				want = context.Canceled
			}
			if !errors.Is(err, want) || attempts.Load() != test.wantCalls {
				t.Fatalf("err=%v attempts=%d，want err=%v attempts=%d", err, attempts.Load(), want, test.wantCalls)
			}
			var likes int64
			if err := f.db.Model(&video.Like{}).Where("video_id = ?", item.ID).Count(&likes).Error; err != nil {
				t.Fatal(err)
			}
			if likes != 0 || rawCounter(t, f, item.ID).LikesCount != 0 || f.countNotificationsFor(t, item.ID) != 0 {
				t.Fatal("失败的事务留下了点赞、计数或通知")
			}
		})
	}
}
