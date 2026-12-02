package video

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type CommentLikeHandler struct{ service *CommentLikeService }

func NewCommentLikeHandler(service *CommentLikeService) *CommentLikeHandler {
	return &CommentLikeHandler{service: service}
}

func (h *CommentLikeHandler) Like(c *gin.Context)   { h.setLiked(c, true) }
func (h *CommentLikeHandler) Unlike(c *gin.Context) { h.setLiked(c, false) }

func (h *CommentLikeHandler) setLiked(c *gin.Context, liked bool) {
	var req CommentLikeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请提供有效的 comment_id"})
		return
	}
	actor, ok := currentAccountID(c)
	if !ok {
		return
	}
	result, err := h.service.SetLiked(c.Request.Context(), req.CommentID, actor, liked)
	if err != nil {
		writeCommentError(c, err)
		return
	}
	message := "点赞成功"
	if !liked {
		message = "取消点赞成功"
	}
	c.JSON(http.StatusOK, gin.H{"message": message, "is_liked": result.IsLiked, "changed": result.Changed})
}
