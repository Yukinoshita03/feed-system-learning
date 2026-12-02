package video

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm/clause"

	driver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

type CounterRepository struct{ db *gorm.DB }

func NewCounterRepository(db *gorm.DB) *CounterRepository { return &CounterRepository{db: db} }

func duplicateKey(err error, key string) bool {
	var mysqlErr *driver.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 && strings.Contains(mysqlErr.Message, key)
}

// interactionError 将删除并发导致的真实外键失败转换成视频不存在。
func interactionError(err error) error {
	var mysqlErr *driver.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1452 {
		return gorm.ErrRecordNotFound
	}
	return err
}

// Fill 一次补齐整页展示计数；元数据缓存里的旧计数始终被覆盖。
func (r *CounterRepository) Fill(ctx context.Context, videos []Video) error {
	if len(videos) == 0 {
		return nil
	}
	ids := make([]uint, len(videos))
	for i, item := range videos {
		ids[i] = item.ID
	}
	var counters []VideoCounter
	if err := r.db.WithContext(ctx).Where("video_id IN ?", ids).Find(&counters).Error; err != nil {
		return err
	}
	byID := make(map[uint]VideoCounter, len(counters))
	for _, counter := range counters {
		byID[counter.VideoID] = counter
	}
	// 视频可能在元数据读完后被删除。仅对缺项再批量确认一次，允许这次已读快照
	// 结束；现存视频缺失投影仍然报错，不把迁移错误静默显示成零。
	missing := make([]uint, 0)
	for _, id := range ids {
		if _, ok := byID[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		var existingIDs []uint
		if err := r.db.WithContext(ctx).Model(&Video{}).Where("id IN ?", missing).Pluck("id", &existingIDs).Error; err != nil {
			return err
		}
		if len(existingIDs) > 0 {
			return fmt.Errorf("视频 %d 的计数投影缺失，请执行离线计数迁移", existingIDs[0])
		}
	}
	for i := range videos {
		counter := byID[videos[i].ID]
		videos[i].LikesCount = max(0, counter.LikesCount)
		videos[i].FavoritesCount = max(0, counter.FavoritesCount)
		videos[i].CommentsCount = max(0, counter.CommentsCount)
	}
	return nil
}

// counterMigrationState records an explicit offline cutover from the old async counters.
type counterMigrationState struct {
	Name        string    `gorm:"primaryKey;size:64"`
	CompletedAt time.Time `gorm:"not null"`
}

func (counterMigrationState) TableName() string { return "counter_migration_states" }

// CheckReady 防止旧数据库未回填就启动新写路径。
func (r *CounterRepository) CheckReady(ctx context.Context) error {
	// A legacy outbox means counters may lag even if every projection row exists.
	// Require an explicit offline rebuild before allowing the synchronous writer to start.
	if r.db.Migrator().HasTable("notification_outbox") {
		if !r.db.Migrator().HasTable(&counterMigrationState{}) {
			return fmt.Errorf("检测到旧版 Outbox，停写并运行 go run ./cmd/migrate-counters -offline 后再启动")
		}
		var state counterMigrationState
		if err := r.db.WithContext(ctx).First(&state, "name = ?", "direct-counter-v1").Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("旧版计数尚未离线回填：停写后运行 go run ./cmd/migrate-counters -offline")
			}
			return err
		}
	}
	var missing int64
	if err := r.db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM videos v
		LEFT JOIN video_counters c ON c.video_id = v.id WHERE c.video_id IS NULL`).Scan(&missing).Error; err != nil {
		return err
	}
	if missing > 0 {
		return fmt.Errorf("有 %d 个视频尚未初始化计数：停写后运行 go run ./cmd/migrate-counters -offline", missing)
	}
	return nil
}

// BackfillOffline 只供明确停写后的迁移命令调用，不在启动或请求路径自动重算。
func (r *CounterRepository) BackfillOffline(ctx context.Context) error {
	if err := r.db.WithContext(ctx).AutoMigrate(&counterMigrationState{}); err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`INSERT INTO video_counters
		(video_id, likes_count, favorites_count, comments_count, updated_at)
		SELECT v.id, COALESCE(l.n, 0), COALESCE(f.n, 0), COALESCE(c.n, 0), UTC_TIMESTAMP(3)
		FROM videos v
		LEFT JOIN (SELECT video_id, COUNT(*) n FROM likes GROUP BY video_id) l ON l.video_id = v.id
		LEFT JOIN (SELECT video_id, COUNT(*) n FROM favorites GROUP BY video_id) f ON f.video_id = v.id
		LEFT JOIN (SELECT video_id, COUNT(*) n FROM comments WHERE is_deleted = false GROUP BY video_id) c ON c.video_id = v.id
		ON DUPLICATE KEY UPDATE likes_count = VALUES(likes_count),
		favorites_count = VALUES(favorites_count), comments_count = VALUES(comments_count),
		updated_at = VALUES(updated_at)`).Error; err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&counterMigrationState{Name: "direct-counter-v1", CompletedAt: time.Now().UTC()}).Error
	})
}
