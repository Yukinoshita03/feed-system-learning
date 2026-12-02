package video

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

var ErrInvalidComment = errors.New("评论必须为 1 到 1000 个字符，视频和评论 ID 必须大于 0")

type CommentService struct {
	repo  *CommentRepository
	likes *CommentLikeRepository
}

func NewCommentService(repo *CommentRepository, likes *CommentLikeRepository) *CommentService {
	return &CommentService{repo: repo, likes: likes}
}

func (s *CommentService) Publish(ctx context.Context, authorID uint, req PublishCommentRequest) (*Comment, error) {
	content := strings.TrimSpace(req.Content)
	if authorID == 0 || req.VideoID == 0 || content == "" || utf8.RuneCountInString(content) > 1000 ||
		(req.ReplyToID != nil && *req.ReplyToID == 0) {
		return nil, ErrInvalidComment
	}
	item := &Comment{VideoID: req.VideoID, AuthorID: authorID, Content: content, ReplyToID: req.ReplyToID}
	err := s.repo.Create(ctx, item)
	return item, err
}

func (s *CommentService) List(ctx context.Context, req ListCommentsRequest) (CommentPage, error) {
	if req.VideoID == 0 {
		return CommentPage{}, ErrInvalidComment
	}
	limit, err := req.PageSize()
	if err != nil {
		return CommentPage{}, err
	}
	items, err := s.repo.List(ctx, req.VideoID, req.BeforeID, limit+1)
	if err != nil {
		return CommentPage{}, err
	}
	return commentPage(items, limit), nil
}

// ListThreads 分页查询一级评论，沿用现有的 ID 游标。
func (s *CommentService) ListThreads(ctx context.Context, req ListCommentsRequest, viewerID uint) (CommentLikePage, error) {
	if req.VideoID == 0 {
		return CommentLikePage{}, ErrInvalidComment
	}
	limit, err := req.PageSize()
	if err != nil {
		return CommentLikePage{}, err
	}
	items, err := s.repo.ListThreads(ctx, req.VideoID, req.BeforeID, limit+1)
	if err != nil {
		return CommentLikePage{}, err
	}
	return s.withLikes(ctx, commentPage(items, limit), viewerID)
}

// ListReplies 分页查询某条一级评论下的回复。
func (s *CommentService) ListReplies(ctx context.Context, req ListRepliesRequest, viewerID uint) (CommentLikePage, error) {
	if req.RootID == 0 {
		return CommentLikePage{}, ErrInvalidComment
	}
	limit, err := req.PageSize()
	if err != nil {
		return CommentLikePage{}, err
	}
	items, err := s.repo.ListReplies(ctx, req.RootID, req.BeforeID, limit+1)
	if err != nil {
		return CommentLikePage{}, err
	}
	return s.withLikes(ctx, commentPage(items, limit), viewerID)
}

// withLikes 只统计实际返回页内的有效评论；已删除占位不暴露历史点赞。
func (s *CommentService) withLikes(ctx context.Context, page CommentPage, viewerID uint) (CommentLikePage, error) {
	ids := make([]uint, 0, len(page.Comments))
	for _, comment := range page.Comments {
		if !comment.IsDeleted {
			ids = append(ids, comment.ID)
		}
	}
	summaries, err := s.likes.summaries(ctx, ids, viewerID)
	if err != nil {
		return CommentLikePage{}, err
	}
	items := make([]CommentLikeView, 0, len(page.Comments))
	for _, comment := range page.Comments {
		summary := summaries[comment.ID]
		items = append(items, CommentLikeView{
			CommentView: comment,
			LikesCount:  summary.LikesCount,
			IsLiked:     summary.IsLiked != 0,
		})
	}
	return CommentLikePage{Comments: items, NextID: page.NextID, HasMore: page.HasMore}, nil
}

func commentPage(items []CommentView, limit int) CommentPage {
	page := CommentPage{Comments: items, HasMore: len(items) > limit}
	if page.HasMore {
		page.Comments = items[:limit]
	}
	if len(page.Comments) > 0 {
		page.NextID = page.Comments[len(page.Comments)-1].ID
	}
	return page
}

func (s *CommentService) Delete(ctx context.Context, commentID, authorID uint) (bool, error) {
	if commentID == 0 || authorID == 0 {
		return false, ErrInvalidComment
	}
	return s.repo.Delete(ctx, commentID, authorID)
}
