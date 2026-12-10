package db

import (
	"errors"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	GistPushStatusPending = iota
	GistPushStatusSyncing
	GistPushStatusSucceeded
	GistPushStatusFailed
)

// GistPushTarget is the external Git repository configured for one gist.
// Its status fields describe the most recent or currently queued synchronization.
type GistPushTarget struct {
	GistID uint `gorm:"primaryKey"`
	Gist   Gist `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;foreignKey:GistID"`

	RemoteURL string `gorm:"size:2048;not null"`
	Status    int
	Attempts  int
	LastError string `gorm:"size:2048"`

	CreatedAt     int64
	UpdatedAt     int64
	LastPushedAt  int64
	NextAttemptAt int64
	PendingDelete bool `gorm:"index"`
}

// GistPushJob is the durable retry queue for external gist pushes. One gist has
// at most one job: another local commit while a job exists just coalesces into
// the next run, which always pushes the gist's complete current file tree.
type GistPushJob struct {
	GistID uint `gorm:"primaryKey"`
	Gist   Gist `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;foreignKey:GistID"`

	Status        int
	Attempts      int
	LastError     string `gorm:"size:2048"`
	NextAttemptAt int64
	CreatedAt     int64
	UpdatedAt     int64
	LockedAt      int64
}

type GistPushTargetDTO struct {
	RemoteURL string `form:"remote_url" validate:"required,max=2048"`
}

func ValidateGistPushRemoteURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("push target URL is required")
	}
	if len(raw) > 2048 {
		return errors.New("push target URL is too long")
	}
	if strings.ContainsAny(raw, "\r\n") {
		return errors.New("push target URL must not contain line breaks")
	}

	// SSH scp-like syntax: git@example.com:owner/repo.git
	if before, after, found := strings.Cut(raw, ":"); found && strings.Contains(before, "@") && !strings.Contains(before, "/") {
		if strings.TrimSpace(after) == "" || strings.HasPrefix(strings.TrimSpace(after), "//") {
			return errors.New("push target URL is invalid")
		}
		return nil
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || strings.ContainsAny(parsed.Scheme, " \t\r\n") {
		return errors.New("push target URL is invalid")
	}
	if parsed.Host == "" && parsed.Opaque == "" && parsed.Path == "" {
		return errors.New("push target URL is invalid")
	}

	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "ssh", "git", "file":
		if parsed.Host == "" && strings.ToLower(parsed.Scheme) != "file" {
			return errors.New("push target URL is invalid")
		}
		return nil
	default:
		return errors.New("push target URL uses an unsupported scheme")
	}
}

func MaskGistPushRemoteURL(raw string) string {
	if at := strings.IndexByte(raw, '@'); at > 0 && !strings.Contains(raw[:at], "/") {
		authority := raw[:at]
		rest := raw[at+1:]
		host, path, found := strings.Cut(rest, ":")
		if found && !strings.ContainsAny(host, "/\\") {
			if username, secret, hasPassword := strings.Cut(authority, ":"); hasPassword && username != "" && secret != "" {
				return username + ":***@" + host + ":" + path
			}
		}
	}

	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return raw
	}
	if parsed.User == nil {
		return raw
	}
	if password, hasPassword := parsed.User.Password(); hasPassword {
		parsed.User = url.UserPassword(parsed.User.Username(), password)
		return strings.Replace(parsed.String(), parsed.User.String()+"@", parsed.User.Username()+":***@", 1)
	}
	parsed.User = url.User(parsed.User.Username())
	return parsed.String()
}

func GetGistPushTarget(gistID uint) (*GistPushTarget, error) {
	var target GistPushTarget
	err := db.Where("gist_id = ? AND pending_delete = ?", gistID, false).First(&target).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &target, nil
}

func GetGistPushTargetForUpdate(tx *gorm.DB, gistID uint) (*GistPushTarget, error) {
	var target GistPushTarget
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("gist_id = ?", gistID).First(&target).Error
	return &target, err
}

func SaveGistPushTarget(gistID uint, remoteURL string) error {
	now := time.Now().Unix()
	return db.Transaction(func(tx *gorm.DB) error {
		var target GistPushTarget
		err := tx.Where("gist_id = ?", gistID).First(&target).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			target = GistPushTarget{
				GistID:        gistID,
				RemoteURL:     remoteURL,
				Status:        GistPushStatusPending,
				NextAttemptAt: now,
				CreatedAt:     now,
				UpdatedAt:     now,
			}
			if err := tx.Create(&target).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			target.RemoteURL = remoteURL
			target.Status = GistPushStatusPending
			target.PendingDelete = false
			target.LastError = ""
			target.NextAttemptAt = now
			target.UpdatedAt = now
			if err := tx.Save(&target).Error; err != nil {
				return err
			}
		}

		return upsertGistPushJob(tx, gistID, now)
	})
}

func DeleteGistPushTarget(gistID uint) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("gist_id = ? AND status <> ?", gistID, GistPushStatusSyncing).
			Delete(&GistPushJob{}).Error; err != nil {
			return err
		}

		var activeJobs int64
		if err := tx.Model(&GistPushJob{}).Where("gist_id = ?", gistID).Count(&activeJobs).Error; err != nil {
			return err
		}
		if activeJobs == 0 {
			return tx.Where("gist_id = ?", gistID).Delete(&GistPushTarget{}).Error
		}

		return tx.Model(&GistPushTarget{}).Where("gist_id = ?", gistID).
			Updates(map[string]any{"pending_delete": true, "updated_at": time.Now().Unix()}).Error
	})
}

func EnqueueGistPush(gistID uint) error {
	now := time.Now().Unix()
	return db.Transaction(func(tx *gorm.DB) error {
		var target GistPushTarget
		if err := tx.Where("gist_id = ? AND pending_delete = ?", gistID, false).First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if err := upsertGistPushJob(tx, gistID, now); err != nil {
			return err
		}
		target.Status = GistPushStatusPending
		target.LastError = ""
		target.NextAttemptAt = now
		target.UpdatedAt = now
		return tx.Save(&target).Error
	})
}

func upsertGistPushJob(tx *gorm.DB, gistID uint, now int64) error {
	var job GistPushJob
	err := tx.Where("gist_id = ?", gistID).First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		job = GistPushJob{
			GistID:        gistID,
			Status:        GistPushStatusPending,
			NextAttemptAt: now,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		return tx.Create(&job).Error
	}
	if err != nil {
		return err
	}

	job.Status = GistPushStatusPending
	job.LastError = ""
	job.NextAttemptAt = now
	job.LockedAt = 0
	job.UpdatedAt = now
	return tx.Save(&job).Error
}

func DueGistPushJobs(limit int) ([]GistPushJob, error) {
	now := time.Now().Unix()
	var jobs []GistPushJob
	err := db.Where("status IN ? AND next_attempt_at <= ?",
		[]int{GistPushStatusPending, GistPushStatusFailed}, now).
		Order("next_attempt_at asc, gist_id asc").
		Limit(limit).
		Find(&jobs).Error
	return jobs, err
}

func ResetInterruptedGistPushJobs() error {
	now := time.Now().Unix()
	return db.Transaction(func(tx *gorm.DB) error {
		var jobIDs []uint
		if err := tx.Model(&GistPushJob{}).
			Where("status = ?", GistPushStatusSyncing).
			Pluck("gist_id", &jobIDs).Error; err != nil {
			return err
		}
		if len(jobIDs) == 0 {
			return nil
		}
		if err := tx.Model(&GistPushJob{}).
			Where("gist_id IN ?", jobIDs).
			Updates(map[string]any{
				"status":          GistPushStatusFailed,
				"last_error":      "interrupted before the push completed",
				"next_attempt_at": now,
				"locked_at":       0,
				"updated_at":      now,
			}).Error; err != nil {
			return err
		}
		return tx.Model(&GistPushTarget{}).
			Where("gist_id IN ?", jobIDs).
			Updates(map[string]any{
				"status":          GistPushStatusFailed,
				"last_error":      "interrupted before the push completed",
				"next_attempt_at": now,
				"updated_at":      now,
			}).Error
	})
}

func ClaimDueGistPushJob(gistID uint) (*GistPushTarget, *GistPushJob, error) {
	var target *GistPushTarget
	var job *GistPushJob

	err := db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().Unix()
		var foundJob GistPushJob
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("gist_id = ? AND status IN ? AND next_attempt_at <= ?",
				gistID, []int{GistPushStatusPending, GistPushStatusFailed}, now).
			First(&foundJob).Error
		if err != nil {
			return err
		}

		foundTarget, err := GetGistPushTargetForUpdate(tx, gistID)
		if err != nil {
			return err
		}

		foundJob.Status = GistPushStatusSyncing
		foundJob.Attempts++
		foundJob.LockedAt = now
		foundJob.UpdatedAt = now
		if err := tx.Save(&foundJob).Error; err != nil {
			return err
		}

		foundTarget.Status = GistPushStatusSyncing
		foundTarget.Attempts = foundJob.Attempts
		foundTarget.LastError = ""
		foundTarget.NextAttemptAt = 0
		foundTarget.UpdatedAt = now
		if err := tx.Save(foundTarget).Error; err != nil {
			return err
		}

		job = &foundJob
		target = foundTarget
		return nil
	})
	return target, job, err
}

func MarkGistPushSucceeded(gistID uint) error {
	now := time.Now().Unix()
	return db.Transaction(func(tx *gorm.DB) error {
		var target GistPushTarget
		targetExists := true
		if err := tx.Where("gist_id = ?", gistID).First(&target).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			targetExists = false
		}
		if err := tx.Where("gist_id = ?", gistID).Delete(&GistPushJob{}).Error; err != nil {
			return err
		}
		if !targetExists {
			return nil
		}
		if target.PendingDelete {
			return tx.Where("gist_id = ?", gistID).Delete(&GistPushTarget{}).Error
		}
		return tx.Model(&GistPushTarget{}).Where("gist_id = ?", gistID).
			Updates(map[string]any{
				"status":          GistPushStatusSucceeded,
				"last_error":      "",
				"last_pushed_at":  now,
				"next_attempt_at": 0,
				"updated_at":      now,
			}).Error
	})
}

func MarkGistPushFailed(gistID uint, pushErr error) error {
	now := time.Now().Unix()
	message := pushErr.Error()
	if len(message) > 2048 {
		message = message[:2048]
	}

	return db.Transaction(func(tx *gorm.DB) error {
		var job GistPushJob
		if err := tx.Where("gist_id = ?", gistID).First(&job).Error; err != nil {
			return err
		}
		var target GistPushTarget
		if err := tx.Where("gist_id = ?", gistID).First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return tx.Where("gist_id = ?", gistID).Delete(&GistPushJob{}).Error
			}
			return err
		}

		backoff := time.Duration(job.Attempts) * time.Minute
		if backoff > 15*time.Minute {
			backoff = 15 * time.Minute
		}
		nextAttempt := time.Now().Add(backoff).Unix()

		job.Status = GistPushStatusFailed
		job.LastError = message
		job.NextAttemptAt = nextAttempt
		job.LockedAt = 0
		job.UpdatedAt = now
		if err := tx.Save(&job).Error; err != nil {
			return err
		}
		if target.PendingDelete {
			if err := tx.Where("gist_id = ?", gistID).Delete(&GistPushJob{}).Error; err != nil {
				return err
			}
			return tx.Where("gist_id = ?", gistID).Delete(&GistPushTarget{}).Error
		}

		return tx.Model(&GistPushTarget{}).Where("gist_id = ?", gistID).
			Updates(map[string]any{
				"status":          GistPushStatusFailed,
				"attempts":        job.Attempts,
				"last_error":      message,
				"next_attempt_at": nextAttempt,
				"updated_at":      now,
			}).Error
	})
}
