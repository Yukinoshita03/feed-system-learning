package video

import "time"

// CommentLike 同时支持一级评论与回复，唯一索引保证同一账号只点赞一次。
type CommentLike struct {
	ID        uint      `gorm:"primaryKey"`
	CommentID uint      `gorm:"not null;uniqueIndex:uq_comment_likes_comment_account,priority:1"`
	AccountID uint      `gorm:"not null;uniqueIndex:uq_comment_likes_comment_account,priority:2"`
	CreatedAt time.Time `gorm:"not null"`
	Comment   *Comment  `gorm:"foreignKey:CommentID;references:ID;constraint:OnDelete:CASCADE" json:"-"`
}

type CommentLikeRequest struct {
	CommentID uint `json:"comment_id" binding:"required"`
}

// CommentLikeView 为分层列表补充点赞信息，旧平铺接口保持原有响应。
type CommentLikeView struct {
	CommentView
	LikesCount int64 `json:"likes_count"`
	IsLiked    bool  `json:"is_liked"`
}

type CommentLikePage struct {
	Comments []CommentLikeView `json:"comments"`
	NextID   uint              `json:"next_id"`
	HasMore  bool              `json:"has_more"`
}
