package v1_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/db"
)

func TestToggleLikeCreatesAndRemovesNotification(t *testing.T) {
	s := setupGetGist(t)
	_, gist, _, _ := s.CreateGistAs(t, "owner", "0")
	otherTok := likeTokenFor(t, s, "other")

	s.APIRequest(t, "PUT", "/api/gists/"+gist.Uuid+"/like", otherTok, nil, 204)
	owner, err := db.GetUserByUsername("owner")
	require.NoError(t, err)
	notifications, err := db.GetNotifications(owner.ID, false, 1, 30)
	require.NoError(t, err)
	require.Len(t, notifications, 1)
	require.Equal(t, db.NotificationLike, notifications[0].Type)
	require.Equal(t, "other", notifications[0].Actor.Username)

	s.APIRequest(t, "PUT", "/api/gists/"+gist.Uuid+"/like", otherTok, nil, 204)
	notifications, err = db.GetNotifications(owner.ID, false, 1, 30)
	require.NoError(t, err)
	require.Empty(t, notifications)
}

func TestForkCreatesNotification(t *testing.T) {
	s := setupGetGist(t)
	_, parent, _, _ := s.CreateGistAs(t, "owner", "0")
	otherTok := apiTokenFor(t, s, "other", db.ReadWritePermission)

	s.APIRequest(t, "POST", "/api/gists/"+parent.Uuid+"/forks", otherTok, nil, 201)
	owner, err := db.GetUserByUsername("owner")
	require.NoError(t, err)
	notifications, err := db.GetNotifications(owner.ID, false, 1, 30)
	require.NoError(t, err)
	require.Len(t, notifications, 1)
	require.Equal(t, db.NotificationFork, notifications[0].Type)
	require.Equal(t, parent.ID, notifications[0].GistID)
	require.Equal(t, "other", notifications[0].Actor.Username)
}
