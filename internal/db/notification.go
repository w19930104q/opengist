package db

import (
	"time"

	"gorm.io/gorm"
)

const (
	NotificationLike = iota
	NotificationFork
)

// Notification is a private, in-app event shown to the owner of a gist.
// It never sends email and is not visible to anyone except its recipient.
type Notification struct {
	ID          uint  `gorm:"primaryKey"`
	RecipientID uint  `gorm:"index:idx_notifications_recipient_archived_read,priority:1;uniqueIndex:idx_notifications_actor_gist_type,priority:4;not null"`
	Recipient   User  `gorm:"foreignKey:RecipientID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" validate:"-"`
	ActorID     uint  `gorm:"index:idx_notifications_actor;uniqueIndex:idx_notifications_actor_gist_type,priority:2;not null"`
	Actor       User  `gorm:"foreignKey:ActorID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" validate:"-"`
	GistID      uint  `gorm:"index:idx_notifications_gist;uniqueIndex:idx_notifications_actor_gist_type,priority:3;not null"`
	Gist        Gist  `gorm:"foreignKey:GistID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" validate:"-"`
	Type        int   `gorm:"uniqueIndex:idx_notifications_actor_gist_type,priority:1;not null"`
	Read        bool  `gorm:"index:idx_notifications_recipient_archived_read,priority:3"`
	Archived    bool  `gorm:"index:idx_notifications_recipient_archived_read,priority:2"`
	CreatedAt   int64 `gorm:"index:idx_notifications_created_at,sort:desc"`
}

// UpsertGistNotification creates an unread, active notification, or revives
// an existing one when the same actor performs the same action on the gist
// again (for example, liking it after an unlike).
func UpsertGistNotification(recipientID, actorID, gistID uint, notificationType int) error {
	if recipientID == 0 || actorID == 0 || recipientID == actorID {
		return nil
	}

	return db.Transaction(func(tx *gorm.DB) error {
		return UpsertGistNotificationTx(tx, recipientID, actorID, gistID, notificationType)
	})
}

func DeleteGistNotification(recipientID, actorID, gistID uint, notificationType int) error {
	return db.Transaction(func(tx *gorm.DB) error {
		return DeleteGistNotificationTx(tx, recipientID, actorID, gistID, notificationType)
	})
}

func UpsertGistNotificationTx(tx *gorm.DB, recipientID, actorID, gistID uint, notificationType int) error {
	if recipientID == 0 || actorID == 0 || recipientID == actorID {
		return nil
	}

	now := time.Now().Unix()
	notification := &Notification{}
	err := tx.Where("recipient_id = ? AND actor_id = ? AND gist_id = ? AND type = ?",
		recipientID, actorID, gistID, notificationType).First(notification).Error
	if err == nil {
		return tx.Model(notification).Updates(map[string]any{
			"read":       false,
			"archived":   false,
			"created_at": now,
		}).Error
	}
	if err != gorm.ErrRecordNotFound {
		return err
	}

	return tx.Create(&Notification{
		RecipientID: recipientID,
		ActorID:     actorID,
		GistID:      gistID,
		Type:        notificationType,
		Read:        false,
		Archived:    false,
		CreatedAt:   now,
	}).Error
}

func DeleteGistNotificationTx(tx *gorm.DB, recipientID, actorID, gistID uint, notificationType int) error {
	return tx.Unscoped().
		Where("recipient_id = ? AND actor_id = ? AND gist_id = ? AND type = ?", recipientID, actorID, gistID, notificationType).
		Delete(&Notification{}).Error
}

func CountUnreadNotifications(userID uint) (int64, error) {
	var count int64
	err := db.Model(&Notification{}).
		Where("recipient_id = ? AND archived = ? AND read = ?", userID, false, false).
		Count(&count).Error
	return count, err
}

func GetNotifications(userID uint, includeArchived bool, page, perPage int) ([]*Notification, error) {
	var notifications []*Notification
	err := db.Preload("Actor").
		Preload("Gist.User").
		Where("recipient_id = ? AND archived = ?", userID, includeArchived).
		Order("created_at desc, id desc").
		Limit(perPage + 1).
		Offset((page - 1) * perPage).
		Find(&notifications).Error
	return notifications, err
}

func GetNotificationForUser(notificationID, userID uint) (*Notification, error) {
	notification := new(Notification)
	err := db.Preload("Actor").
		Preload("Gist.User").
		Where("id = ? AND recipient_id = ?", notificationID, userID).
		First(notification).Error
	return notification, err
}

func (notification *Notification) MarkRead() error {
	return db.Model(notification).Update("read", true).Error
}

func (notification *Notification) SetArchived(archived bool) error {
	return db.Model(notification).Updates(map[string]any{
		"archived": archived,
		"read":     true,
	}).Error
}

func MarkAllNotificationsRead(userID uint) error {
	return db.Model(&Notification{}).
		Where("recipient_id = ? AND archived = ? AND read = ?", userID, false, false).
		Update("read", true).Error
}

func ArchiveAllNotifications(userID uint) error {
	return db.Model(&Notification{}).
		Where("recipient_id = ? AND archived = ?", userID, false).
		Updates(map[string]any{
			"archived": true,
			"read":     true,
		}).Error
}

// NotificationURL returns the source gist for both like and fork events. The
// actor is identified in the notification text, while the link stays stable
// even if the actor's own fork is later removed.
func (notification *Notification) NotificationURL() string {
	if notification.Gist.User.ID == 0 {
		return ""
	}
	return "/" + notification.Gist.User.Username + "/" + notification.Gist.Identifier()
}
