package video

import (
	"context"
	"errors"
	"feed-system-learning/internal/notification"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type CommentRepository struct {
	db     *gorm.DB
	videos *VideoRepository
}

func NewCommentRepository(db *gorm.DB, videos *VideoRepository) *CommentRepository {
	return &CommentRepository{db: db, videos: videos}
}

// Create 在同一事务中提交正文、计数和通知。
func (r *CommentRepository) Create(ctx context.Context, item *Comment) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current Video
		if err := tx.Select("id", "author_id").First(&current, item.VideoID).Error; err != nil {
			return err
		}
		receiverID := current.AuthorID
		var replyToID uint
		if item.ReplyToID != nil {
			var target Comment
			// 锁住被回复评论，避免它在校验后、提交前被删除。
			if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
				Where("id = ? AND video_id = ? AND is_deleted = ?", *item.ReplyToID, item.VideoID, false).
				First(&target).Error; err != nil {
				return err
			}
			rootID := target.ID
			if target.RootID != nil {
				rootID = *target.RootID
			}
			item.RootID = &rootID
			receiverID = target.AuthorID
			replyToID = target.ID
		}
		if err := tx.Create(item).Error; err != nil {
			return interactionError(err)
		}
		if err := recordCounterDelta(tx, item.VideoID, KindComment, 1); err != nil {
			return err
		}
		if receiverID != item.AuthorID {
			if err := notification.NewRepository(tx).CreateCommentNotification(ctx, notification.CommentCreatedEvent{
				CommentID:  item.ID,
				VideoID:    item.VideoID,
				ActorID:    item.AuthorID,
				ReceiverID: receiverID,
				ReplyToID:  replyToID,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// List 只选择评论和公开用户名，不把账号密码或凭证带到响应里。
func (r *CommentRepository) List(ctx context.Context, videoID, beforeID uint, limit int) ([]CommentView, error) {
	var current Video
	if err := r.db.WithContext(ctx).Select("id").First(&current, videoID).Error; err != nil {
		return nil, err
	}
	items := make([]CommentView, 0)
	query := r.commentViews(ctx).
		Where("comments.video_id = ? AND comments.is_deleted = ?", videoID, false)
	if beforeID > 0 {
		query = query.Where("comments.id < ?", beforeID)
	}
	err := query.Order("comments.id DESC").Limit(limit).Scan(&items).Error
	return items, err
}

// ListThreads 返回视频的一级评论，包括已删除但保留楼层的占位。
func (r *CommentRepository) ListThreads(ctx context.Context, videoID, beforeID uint, limit int) ([]CommentView, error) {
	var current Video
	if err := r.db.WithContext(ctx).Select("id").First(&current, videoID).Error; err != nil {
		return nil, err
	}
	items := make([]CommentView, 0)
	query := r.commentViews(ctx).Where("comments.video_id = ? AND comments.root_id IS NULL", videoID)
	if beforeID > 0 {
		query = query.Where("comments.id < ?", beforeID)
	}
	err := query.Order("comments.id DESC").Limit(limit).Scan(&items).Error
	return items, err
}

// ListReplies 以一级评论 ID 查询回复；保留已删除回复以维持回复关系。
func (r *CommentRepository) ListReplies(ctx context.Context, rootID, beforeID uint, limit int) ([]CommentView, error) {
	var root Comment
	if err := r.db.WithContext(ctx).Select("id").Where("id = ? AND root_id IS NULL", rootID).First(&root).Error; err != nil {
		return nil, err
	}
	items := make([]CommentView, 0)
	query := r.commentViews(ctx).Where("comments.root_id = ?", rootID)
	if beforeID > 0 {
		query = query.Where("comments.id < ?", beforeID)
	}
	err := query.Order("comments.id DESC").Limit(limit).Scan(&items).Error
	return items, err
}

func (r *CommentRepository) commentViews(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx).Model(&Comment{}).
		Select("comments.*, accounts.username, COALESCE(reply_accounts.username, '') AS reply_to_username").
		Joins("JOIN accounts ON accounts.id = comments.author_id").
		Joins("LEFT JOIN comments AS reply_targets ON reply_targets.id = comments.reply_to_id").
		Joins("LEFT JOIN accounts AS reply_accounts ON reply_accounts.id = reply_targets.author_id")
}

// Delete 只允许作者删除；正文删除和计数扣减在同一事务提交。
func (r *CommentRepository) Delete(ctx context.Context, commentID, authorID uint) (bool, error) {
	var changed bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var item Comment
		if err := tx.First(&item, commentID).Error; err != nil {
			return err
		}
		if item.AuthorID != authorID {
			return ErrCommentForbidden
		}
		result := tx.Model(&Comment{}).
			Where("id = ? AND author_id = ? AND is_deleted = ?", commentID, authorID, false).
			Updates(map[string]any{"is_deleted": true, "content": ""})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := recordCounterDelta(tx, item.VideoID, KindComment, -1); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

var ErrCommentForbidden = errors.New("只能删除自己的评论")
