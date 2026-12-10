package db

import (
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/config"
)

func TestNotificationIndexes(t *testing.T) {
	require.NoError(t, config.InitConfig("", io.Discard))
	config.C.OpengistHome = t.TempDir()
	require.NoError(t, Setup("opengist.db"))
	t.Cleanup(func() { _ = Close() })

	indexes, err := db.Migrator().GetIndexes(&Notification{})
	require.NoError(t, err)

	indexNames := make(map[string]bool, len(indexes))
	for _, index := range indexes {
		indexNames[index.Name()] = true
	}

	require.True(t, indexNames["idx_notifications_recipient_archived_read"])
	require.True(t, indexNames["idx_notifications_created_at"])
	require.True(t, indexNames["idx_notifications_actor_gist_type"])
}
