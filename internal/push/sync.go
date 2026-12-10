package push

import (
	"errors"
	"strconv"

	"github.com/rs/zerolog/log"
	"github.com/thomiceli/opengist/internal/db"
	"github.com/thomiceli/opengist/internal/git"
	"gorm.io/gorm"
)

const batchSize = 20

func RegisterEnqueuer() {
	db.SetGistPushEnqueuer(db.EnqueueGistPush)
}

// RecoverInterruptedJobs marks jobs left in the in-memory syncing state by a
// crashed process as failed again, so their backoff timer can resume.
func RecoverInterruptedJobs() {
	if err := db.ResetInterruptedGistPushJobs(); err != nil {
		log.Error().Err(err).Msg("Cannot recover interrupted external gist push jobs")
	}
}

// RunDueJobs pushes all gists whose retry time has arrived. Each gist is
// claimed atomically, so multiple Opengist instances sharing a database do not
// push the same gist at the same time.
func RunDueJobs() {
	jobs, err := db.DueGistPushJobs(batchSize)
	if err != nil {
		log.Error().Err(err).Msg("Cannot list external gist push jobs")
		return
	}

	for _, job := range jobs {
		target, claimedJob, err := db.ClaimDueGistPushJob(job.GistID)
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				log.Error().Err(err).Uint("gist_id", job.GistID).Msg("Cannot claim external gist push job")
			}
			continue
		}

		gist, err := db.GetGistByID(strconv.FormatUint(uint64(claimedJob.GistID), 10))
		if err != nil {
			_ = db.MarkGistPushFailed(job.GistID, err)
			log.Error().Err(err).Uint("gist_id", job.GistID).Msg("Cannot load gist for external push")
			continue
		}

		err = git.SyncGistToRemote(gist.User.Username, gist.Uuid, target.RemoteURL)
		if err != nil {
			if markErr := db.MarkGistPushFailed(job.GistID, err); markErr != nil {
				log.Error().Err(markErr).Uint("gist_id", job.GistID).Msg("Cannot persist external push failure")
			}
			log.Warn().Err(err).Uint("gist_id", job.GistID).Msg("External gist push failed; it will be retried")
			continue
		}

		if err := db.MarkGistPushSucceeded(job.GistID); err != nil {
			log.Error().Err(err).Uint("gist_id", job.GistID).Msg("External gist push succeeded but its status could not be saved")
		}
	}
}
