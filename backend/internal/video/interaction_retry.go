package video

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	driver "github.com/go-sql-driver/mysql"
)

// retryLikeDeadlock 只重试确定已整笔回滚的 MySQL 死锁事务。
func retryLikeDeadlock(ctx context.Context, run func() (LikeResult, error)) (LikeResult, error) {
	const maxDeadlockRetries = 3
	for attempt := 0; ; attempt++ {
		result, err := run()
		if err == nil {
			return result, nil
		}
		var mysqlErr *driver.MySQLError
		if !errors.As(err, &mysqlErr) || mysqlErr.Number != 1213 || attempt >= maxDeadlockRetries {
			return LikeResult{}, err
		}
		// 轻微退避和随机抖动，让同时被回滚的请求错开再次抢锁。
		delay := (5 * time.Millisecond) << attempt
		delay += time.Duration(rand.Int64N(int64(delay)))
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return LikeResult{}, ctx.Err()
		case <-timer.C:
		}
	}
}
