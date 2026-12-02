package video

import (
	"context"
	"errors"
)

var ErrInvalidCommentLike = errors.New("评论 ID 和账号 ID 必须大于 0")

type CommentLikeService struct{ repo *CommentLikeRepository }

func NewCommentLikeService(repo *CommentLikeRepository) *CommentLikeService {
	return &CommentLikeService{repo: repo}
}

func (s *CommentLikeService) SetLiked(ctx context.Context, commentID, accountID uint, liked bool) (LikeResult, error) {
	if commentID == 0 || accountID == 0 {
		return LikeResult{}, ErrInvalidCommentLike
	}
	return s.repo.SetLiked(ctx, commentID, accountID, liked)
}
