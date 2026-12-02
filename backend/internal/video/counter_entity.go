package video

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

// VideoCounter 是与互动事实在同一事务中更新的展示计数。
type VideoCounter struct {
	VideoID        uint  `gorm:"primaryKey;autoIncrement:false"`
	LikesCount     int64 `gorm:"not null;default:0"`
	FavoritesCount int64 `gorm:"not null;default:0"`
	CommentsCount  int64 `gorm:"not null;default:0"`
	UpdatedAt      time.Time
	Video          *Video `gorm:"foreignKey:VideoID;references:ID;constraint:OnDelete:CASCADE" json:"-"`
}

// recordCounterDelta 必须在互动事实变更的同一事务中调用。
func recordCounterDelta(tx *gorm.DB, videoID uint, kind string, delta int64) error {
	if videoID == 0 || (delta != 1 && delta != -1) {
		return fmt.Errorf("无效计数增量")
	}
	var column string
	switch kind {
	case KindLike:
		column = "likes_count"
	case KindFavorite:
		column = "favorites_count"
	case KindComment:
		column = "comments_count"
	default:
		return fmt.Errorf("无效计数类型: %s", kind)
	}
	result := tx.Model(&VideoCounter{}).Where("video_id = ?", videoID).
		Updates(map[string]any{column: gorm.Expr(column+" + ?", delta), "updated_at": time.Now().UTC()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("视频 %d 的计数投影缺失，请停写回填", videoID)
	}
	return nil
}
