package video

import (
	"context"

	"feed-system-learning/internal/notification"

	"gorm.io/gorm"
)

type LikeRepository struct {
	db     *gorm.DB
	videos *VideoRepository
}

func NewLikeRepository(db *gorm.DB, videos *VideoRepository) *LikeRepository {
	return &LikeRepository{db: db, videos: videos}
}

// SetLiked 在同一事务中提交点赞、计数和通知。
// MySQL 死锁会回滚整个事务，因此只对明确的 1213 错误做有限次完整重试。
func (r *LikeRepository) SetLiked(ctx context.Context, videoID, accountID uint, liked bool) (LikeResult, error) {
	return retryLikeDeadlock(ctx, func() (LikeResult, error) {
		return r.setLikedOnce(ctx, videoID, accountID, liked)
	})
}

func (r *LikeRepository) setLikedOnce(ctx context.Context, videoID, accountID uint, liked bool) (LikeResult, error) {
	result := LikeResult{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current Video
		if err := tx.Select("id", "author_id").First(&current, videoID).Error; err != nil {
			return err
		}
		result = LikeResult{IsLiked: liked}
		if liked {
			existing := Like{VideoID: videoID, AccountID: accountID}
			if err := tx.Create(&existing).Error; err != nil {
				if duplicateKey(err, "uq_likes_video_account") {
					return nil
				}
				return interactionError(err)
			}
			if err := recordCounterDelta(tx, videoID, KindLike, 1); err != nil {
				return err
			}
			if current.AuthorID != accountID {
				if err := notification.NewRepository(tx).CreateLikeNotification(ctx, notification.LikeCreatedEvent{
					LikeID:     existing.ID,
					VideoID:    videoID,
					ActorID:    accountID,
					ReceiverID: current.AuthorID,
				}); err != nil {
					return err
				}
			}
			result.Changed = true
		} else {
			deleted := tx.Where("video_id = ? AND account_id = ?", videoID, accountID).Delete(&Like{})
			if deleted.Error != nil {
				return deleted.Error
			}
			if deleted.RowsAffected > 0 {
				if err := recordCounterDelta(tx, videoID, KindLike, -1); err != nil {
					return err
				}
				result.Changed = true
			}
		}
		return nil
	})
	if err != nil {
		return LikeResult{}, err
	}
	return result, nil
}

func (r *LikeRepository) IsLiked(ctx context.Context, videoID, accountID uint) (bool, error) {
	var item Video
	if err := r.db.WithContext(ctx).Select("id").First(&item, videoID).Error; err != nil {
		return false, err
	}
	var count int64
	err := r.db.WithContext(ctx).Model(&Like{}).
		Where("video_id = ? AND account_id = ?", videoID, accountID).Count(&count).Error
	return count > 0, err
}

// ListLikedVideos 只读取当前账号的点赞，按点赞时间倒序，最多返回 200 条。
func (r *LikeRepository) ListLikedVideos(ctx context.Context, accountID uint) ([]Video, error) {
	videos := make([]Video, 0)
	err := r.db.WithContext(ctx).Model(&Video{}).Select("videos.*").
		Joins("JOIN likes ON likes.video_id = videos.id").
		Where("likes.account_id = ?", accountID).
		Order("likes.created_at DESC, likes.id DESC").Limit(200).Find(&videos).Error
	if err == nil {
		err = r.videos.FillCounters(ctx, videos)
	}
	return videos, err
}
