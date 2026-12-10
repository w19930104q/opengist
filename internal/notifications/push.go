package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/thomiceli/opengist/internal/config"
	"github.com/thomiceli/opengist/internal/db"
	"github.com/thomiceli/opengist/internal/git"
)

const (
	claimLease   = 2 * time.Minute
	requestLimit = 64 * 1024
	pollInterval = 5 * time.Second
	maxCommits   = 20
	zeroCommit   = "0000000000000000000000000000000000000000"
)

var httpClient = &http.Client{Timeout: 30 * time.Second}

type Commit struct {
	Hash      string `json:"hash"`
	Author    string `json:"author"`
	Email     string `json:"email"`
	Timestamp int64  `json:"timestamp"`
	Subject   string `json:"subject"`
}

type PushPayload struct {
	Event       string   `json:"event"`
	GistID      uint     `json:"gist_id"`
	GistUUID    string   `json:"gist_uuid"`
	Identifier  string   `json:"identifier"`
	Owner       string   `json:"owner"`
	URL         string   `json:"url"`
	Visibility  string   `json:"visibility"`
	Ref         string   `json:"ref"`
	Before      string   `json:"before"`
	After       string   `json:"after"`
	Private     bool     `json:"private"`
	Commits     []Commit `json:"commits"`
	CommitCount int      `json:"commit_count"`
	Truncated   bool     `json:"truncated"`
}

func Enabled() bool {
	return config.C.CIWebhookURL != ""
}

// EnqueuePush stores one notification per updated ref. It performs only local
// metadata reads and one database insert, so network delivery never adds time
// to the Git push response.
func EnqueuePush(gist *db.Gist, gistURL, ref, before, after string) error {
	if !Enabled() || gist == nil {
		return nil
	}
	if after == "" || strings.EqualFold(after, zeroCommit) {
		return nil
	}

	revisionRange := after
	if before != "" && !strings.EqualFold(before, zeroCommit) {
		revisionRange = before + ".." + after
	}

	summaries, err := git.GetCommitSummaries(gist.User.Username, gist.Uuid, revisionRange, maxCommits)
	if err != nil {
		return fmt.Errorf("read commit summaries: %w", err)
	}

	commits := make([]Commit, 0, len(summaries))
	for _, summary := range summaries {
		commits = append(commits, Commit{
			Hash:      summary.Hash,
			Author:    summary.Author,
			Email:     summary.Email,
			Timestamp: summary.Timestamp,
			Subject:   summary.Subject,
		})
	}

	if gistURL == "" {
		gistURL = strings.TrimSuffix(config.C.ExternalUrl, "/") + "/" + gist.User.Username + "/" + gist.Identifier()
	}

	payload := PushPayload{
		Event:       "push",
		GistID:      gist.ID,
		GistUUID:    gist.Uuid,
		Identifier:  gist.Identifier(),
		Owner:       gist.User.Username,
		URL:         gistURL,
		Visibility:  gist.Private.String(),
		Ref:         ref,
		Before:      before,
		After:       after,
		Private:     gist.Private != db.PublicVisibility,
		Commits:     commits,
		CommitCount: len(commits),
		Truncated:   len(commits) == maxCommits,
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode push notification: %w", err)
	}

	now := time.Now().Unix()
	notification := db.PushNotification{
		GistID:        gist.ID,
		Ref:           ref,
		BeforeCommit:  before,
		AfterCommit:   after,
		Payload:       string(encoded),
		Status:        db.PushNotificationPending,
		MaxAttempts:   config.C.CIWebhookRetries + 1,
		NextAttemptAt: now,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	if err := db.CreatePushNotification(&notification); err != nil {
		return fmt.Errorf("store push notification: %w", err)
	}
	return nil
}

func Start(ctx context.Context) func() {
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() {
		defer close(done)
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()

		processDueNotifications(workerCtx)
		for {
			select {
			case <-workerCtx.Done():
				return
			case <-ticker.C:
				processDueNotifications(workerCtx)
			}
		}
	}()

	return func() {
		stop()
		<-done
	}
}

func processDueNotifications(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		notification, err := db.ClaimDuePushNotification(claimLease)
		if err != nil {
			log.Error().Err(err).Msg("Failed to claim push notification")
			return
		}
		if notification == nil {
			return
		}

		deliver(ctx, notification)
	}
}

func deliver(ctx context.Context, notification *db.PushNotification) {
	requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, config.C.CIWebhookURL, bytes.NewBufferString(notification.Payload))
	if err != nil {
		markFailed(notification, fmt.Errorf("build CI request: %w", err))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Opengist-CI-Webhook")

	resp, err := httpClient.Do(req)
	if err != nil {
		scheduleOrFail(notification, err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := db.UpdatePushNotificationDelivery(notification.ID, db.PushNotificationSuccess, notification.Attempts+1, time.Now().Unix(), ""); err != nil {
			log.Error().Err(err).Uint64("notification_id", uint64(notification.ID)).Msg("Failed to update push notification status")
		}
		return
	}

	// Drain a bounded amount so the connection can be reused while keeping error
	// details useful on the gist page.
	buf, _ := io.ReadAll(io.LimitReader(resp.Body, requestLimit))
	message := strings.TrimSpace(string(buf))
	if message == "" {
		message = http.StatusText(resp.StatusCode)
	}
	scheduleOrFail(notification, fmt.Errorf("CI responded with HTTP %d: %s", resp.StatusCode, message))
}

func scheduleOrFail(notification *db.PushNotification, deliveryErr error) {
	attempts := notification.Attempts + 1
	if attempts >= notification.MaxAttempts {
		markFailed(notification, deliveryErr)
		return
	}

	backoff, err := time.ParseDuration(config.C.CIWebhookRetryBackoff)
	if err != nil || backoff <= 0 {
		backoff = 10 * time.Second
	}

	nextAttemptAt := time.Now().Add(time.Duration(attempts) * backoff).Unix()
	if err := db.UpdatePushNotificationDelivery(notification.ID, db.PushNotificationPending, attempts, nextAttemptAt, deliveryErr.Error()); err != nil {
		log.Error().Err(err).Uint64("notification_id", uint64(notification.ID)).Msg("Failed to schedule push notification retry")
	}
}

func markFailed(notification *db.PushNotification, deliveryErr error) {
	errMessage := ""
	if deliveryErr != nil {
		errMessage = deliveryErr.Error()
	}
	if err := db.UpdatePushNotificationDelivery(notification.ID, db.PushNotificationFailed, notification.Attempts+1, time.Now().Unix(), errMessage); err != nil {
		log.Error().Err(err).Uint64("notification_id", uint64(notification.ID)).Msg("Failed to mark push notification failed")
	}
}
