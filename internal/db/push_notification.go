package db

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

type PushNotificationStatus string

const (
	PushNotificationPending PushNotificationStatus = "pending"
	PushNotificationSuccess PushNotificationStatus = "success"
	PushNotificationFailed  PushNotificationStatus = "failed"
)

// PushNotification is the durable outbox record for one push event. The
// payload is built before it reaches this model, so private gists never persist
// file contents or commit message bodies.
type PushNotification struct {
	ID            uint                   `gorm:"primaryKey" json:"-"`
	GistID        uint                   `gorm:"not null;index"`
	Gist          Gist                   `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;foreignKey:GistID" json:"-"`
	Ref           string                 `gorm:"size:255;not null;index"`
	BeforeCommit  string                 `gorm:"size:40;not null"`
	AfterCommit   string                 `gorm:"size:40;not null"`
	Payload       string                 `gorm:"type:text;not null"`
	Status        PushNotificationStatus `gorm:"size:20;not null;index"`
	Attempts      int                    `gorm:"not null;default:0"`
	MaxAttempts   int                    `gorm:"not null;default:1"`
	NextAttemptAt int64                  `gorm:"not null;index"`
	LastError     string                 `gorm:"type:text"`
	CreatedAt     int64
	UpdatedAt     int64
}

func CreatePushNotification(notification *PushNotification) error {
	return db.Create(notification).Error
}

// ClaimDuePushNotification atomically reserves one due notification for a
// worker. Moving next_attempt_at into the future makes the same row invisible
// to other instances while the HTTP request is in flight.
func ClaimDuePushNotification(lease time.Duration) (*PushNotification, error) {
	now := time.Now().Unix()
	var notification PushNotification

	err := db.Where("status = ? AND next_attempt_at <= ?", PushNotificationPending, now).
		Order("id asc").
		First(&notification).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}

	res := db.Model(&PushNotification{}).
		Where("id = ? AND status = ? AND next_attempt_at <= ?", notification.ID, PushNotificationPending, now).
		Update("next_attempt_at", time.Now().Add(lease).Unix())
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, nil
	}

	notification.NextAttemptAt = time.Now().Add(lease).Unix()
	return &notification, nil
}

func GetPushNotificationsForGist(gistID uint, limit int) ([]PushNotification, error) {
	var notifications []PushNotification
	err := db.Where("gist_id = ?", gistID).
		Order("id desc").
		Limit(limit).
		Find(&notifications).Error
	return notifications, err
}

func UpdatePushNotificationDelivery(id uint, status PushNotificationStatus, attempts int, nextAttemptAt int64, lastError string) error {
	return db.Model(&PushNotification{}).Where("id = ?", id).
		Updates(map[string]any{
			"status":          status,
			"attempts":        attempts,
			"next_attempt_at": nextAttemptAt,
			"last_error":      lastError,
		}).Error
}
