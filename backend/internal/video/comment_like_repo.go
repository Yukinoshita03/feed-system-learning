package video

import (
	"context"

	"feed-system-learning/internal/notification"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CommentLikeRepository struct{ db *gorm.DB }

func NewCommentLikeRepository(db *gorm.DB) *CommentLikeRepository {
	return &CommentLikeRepository{db: db}
}

// SetLiked 对目标评论加共享锁，确保点赞事务提交前它不会被删除。
func (r *CommentLikeRepository) SetLiked(ctx context.Context, commentID, accountID uint, liked bool) (LikeResult, error) {
	return retryLikeDeadlock(ctx, func() (LikeResult, error) {
		return r.setLikedOnce(ctx, commentID, accountID, liked)
	})
}

func (r *CommentLikeRepository) setLikedOnce(ctx context.Context, commentID, accountID uint, liked bool) (LikeResult, error) {
	result := LikeResult{IsLiked: liked}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var comment Comment
		if err := tx.Select("id", "video_id", "author_id").
			Clauses(clause.Locking{Strength: "SHARE"}).
			Where("id = ? AND is_deleted = ?", commentID, false).
			First(&comment).Error; err != nil {
			return err
		}

		if !liked {
			deleted := tx.Where("comment_id = ? AND account_id = ?", commentID, accountID).Delete(&CommentLike{})
			if deleted.Error != nil {
				return deleted.Error
			}
			result.Changed = deleted.RowsAffected > 0
			return nil
		}

		item := CommentLike{CommentID: commentID, AccountID: accountID}
		if err := tx.Create(&item).Error; err != nil {
			if duplicateKey(err, "uq_comment_likes_comment_account") {
				return nil
			}
			return interactionError(err)
		}
		if comment.AuthorID != accountID {
			if err := notification.NewRepository(tx).CreateCommentLikeNotification(ctx, notification.CommentLikeCreatedEvent{
				CommentLikeID: item.ID,
				CommentID:     comment.ID,
				VideoID:       comment.VideoID,
				ActorID:       accountID,
				ReceiverID:    comment.AuthorID,
			}); err != nil {
				return err
			}
		}
		result.Changed = true
		return nil
	})
	if err != nil {
		return LikeResult{}, err
	}
	return result, nil
}

type commentLikeSummary struct {
	CommentID  uint  `gorm:"column:comment_id"`
	LikesCount int64 `gorm:"column:likes_count"`
	IsLiked    int   `gorm:"column:is_liked"`
}

// summaries 用一次聚合读取当前页的点赞数和当前用户的状态。
func (r *CommentLikeRepository) summaries(ctx context.Context, commentIDs []uint, viewerID uint) (map[uint]commentLikeSummary, error) {
	byComment := make(map[uint]commentLikeSummary, len(commentIDs))
	if len(commentIDs) == 0 {
		return byComment, nil
	}
	var summaries []commentLikeSummary
	err := r.db.WithContext(ctx).Model(&CommentLike{}).
		Select("comment_id, COUNT(*) AS likes_count, MAX(CASE WHEN ? <> 0 AND account_id = ? THEN 1 ELSE 0 END) AS is_liked", viewerID, viewerID).
		Where("comment_id IN ?", commentIDs).
		Group("comment_id").Scan(&summaries).Error
	if err != nil {
		return nil, err
	}
	for _, summary := range summaries {
		byComment[summary.CommentID] = summary
	}
	return byComment, nil
}
