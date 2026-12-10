package notification_test

import (
	"io"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/db"
	webtest "github.com/thomiceli/opengist/internal/web/test"
)

func TestLikeNotificationLifecycle(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	s.Register(t, "thomas")
	s.Register(t, "alice")
	_, gist, username, identifier := s.CreateGist(t, "0")

	s.Login(t, "alice")
	s.Request(t, "POST", "/"+username+"/"+identifier+"/like", nil, 302)

	s.Login(t, "thomas")
	unread, err := db.CountUnreadNotifications(s.User().ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), unread)
	s.Request(t, "GET", "/", nil, 200)
	unreadFromContext, ok := s.ContextData("unreadNotifications")
	require.True(t, ok)
	require.Equal(t, int64(1), unreadFromContext)

	notifications, err := db.GetNotifications(s.User().ID, false, 1, 30)
	require.NoError(t, err)
	require.Len(t, notifications, 1)
	notification := notifications[0]
	require.Equal(t, db.NotificationLike, notification.Type)
	require.Equal(t, "alice", notification.Actor.Username)
	require.Equal(t, gist.ID, notification.GistID)
	require.False(t, notification.Read)
	require.False(t, notification.Archived)

	resp := s.Request(t, "GET", "/-/notifications", nil, 200)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "alice")
	require.Contains(t, string(body), "liked your gist")
	require.Contains(t, string(body), "bg-red-500")

	s.Request(t, "POST", "/-/notifications/"+itoa(notification.ID)+"/read", url.Values{}, 302)
	reloaded, err := db.GetNotificationForUser(notification.ID, s.User().ID)
	require.NoError(t, err)
	require.True(t, reloaded.Read)

	unread, err = db.CountUnreadNotifications(s.User().ID)
	require.NoError(t, err)
	require.Zero(t, unread)

	s.Request(t, "POST", "/-/notifications/"+itoa(notification.ID)+"/archive", url.Values{}, 302)
	reloaded, err = db.GetNotificationForUser(notification.ID, s.User().ID)
	require.NoError(t, err)
	require.True(t, reloaded.Archived)

	active, err := db.GetNotifications(s.User().ID, false, 1, 30)
	require.NoError(t, err)
	require.Empty(t, active)
	archived, err := db.GetNotifications(s.User().ID, true, 1, 30)
	require.NoError(t, err)
	require.Len(t, archived, 1)

	s.Request(t, "POST", "/-/notifications/"+itoa(notification.ID)+"/unarchive?archived=1", url.Values{}, 302)
	reloaded, err = db.GetNotificationForUser(notification.ID, s.User().ID)
	require.NoError(t, err)
	require.False(t, reloaded.Archived)
	require.True(t, reloaded.Read)

	s.Login(t, "alice")
	s.Request(t, "POST", "/"+username+"/"+identifier+"/like", nil, 302)
	s.Request(t, "POST", "/"+username+"/"+identifier+"/like", nil, 302)
	s.Login(t, "thomas")
	reloadedNotifications, err := db.GetNotifications(s.User().ID, false, 1, 30)
	require.NoError(t, err)
	require.Len(t, reloadedNotifications, 1)
	reloaded = reloadedNotifications[0]
	require.False(t, reloaded.Read)
	require.False(t, reloaded.Archived)

	s.Login(t, "alice")
	s.Request(t, "POST", "/"+username+"/"+identifier+"/like", nil, 302)
	s.Login(t, "thomas")
	notifications, err = db.GetNotifications(s.User().ID, false, 1, 30)
	require.NoError(t, err)
	require.Empty(t, notifications)
}

func TestForkNotificationFromWebAndOpen(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	s.Register(t, "thomas")
	s.Register(t, "alice")
	_, gist, username, identifier := s.CreateGist(t, "0")

	s.Login(t, "alice")
	s.Request(t, "POST", "/"+username+"/"+identifier+"/fork", nil, 302)

	s.Login(t, "thomas")
	notifications, err := db.GetNotifications(s.User().ID, false, 1, 30)
	require.NoError(t, err)
	require.Len(t, notifications, 1)
	require.Equal(t, db.NotificationFork, notifications[0].Type)

	resp := s.Request(t, "GET", "/-/notifications/"+itoa(notifications[0].ID)+"/open", nil, 302)
	require.Equal(t, "/"+username+"/"+identifier, resp.Header.Get("Location"))

	reloaded, err := db.GetNotificationForUser(notifications[0].ID, s.User().ID)
	require.NoError(t, err)
	require.True(t, reloaded.Read)
	require.Equal(t, gist.ID, reloaded.GistID)
}

func TestNotificationPrivacyAndBulkActions(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	s.Register(t, "thomas")
	s.Register(t, "alice")
	_, _, username, identifier := s.CreateGist(t, "0")

	s.Login(t, "alice")
	s.Request(t, "POST", "/"+username+"/"+identifier+"/like", nil, 302)
	s.Request(t, "GET", "/-/notifications", nil, 200)

	alice := s.User()
	aliceNotifications, err := db.GetNotifications(alice.ID, false, 1, 30)
	require.NoError(t, err)
	require.Empty(t, aliceNotifications)

	s.Login(t, "thomas")
	notifications, err := db.GetNotifications(s.User().ID, false, 1, 30)
	require.NoError(t, err)
	require.Len(t, notifications, 1)

	s.Login(t, "alice")
	s.Request(t, "GET", "/-/notifications/"+itoa(notifications[0].ID)+"/open", nil, 404)
	s.Request(t, "POST", "/-/notifications/"+itoa(notifications[0].ID)+"/archive", url.Values{}, 404)

	s.Login(t, "thomas")
	s.Request(t, "POST", "/-/notifications/archive-all", url.Values{}, 302)
	reloaded, err := db.GetNotificationForUser(notifications[0].ID, s.User().ID)
	require.NoError(t, err)
	require.True(t, reloaded.Archived)
	require.True(t, reloaded.Read)
}

func TestNotificationsArePaged(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	s.Register(t, "owner")
	_, gist, _, _ := s.CreateGistAs(t, "owner", "0")
	owner, err := db.GetUserByUsername("owner")
	require.NoError(t, err)

	for i := 0; i < 31; i++ {
		actorName := "actor" + strconv.Itoa(i)
		s.Register(t, actorName)
		actor, err := db.GetUserByUsername(actorName)
		require.NoError(t, err)
		require.NoError(t, db.UpsertGistNotification(owner.ID, actor.ID, gist.ID, db.NotificationLike))
	}

	first, err := db.GetNotifications(owner.ID, false, 1, 30)
	require.NoError(t, err)
	require.Len(t, first, 31)
	second, err := db.GetNotifications(owner.ID, false, 2, 30)
	require.NoError(t, err)
	require.Len(t, second, 1)
	require.NotEqual(t, first[0].ID, second[0].ID)

	s.Login(t, "owner")
	resp := s.Request(t, "GET", "/-/notifications?page=2", nil, 200)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "/-/notifications?page=1")
}

func itoa(id uint) string {
	return strconv.FormatUint(uint64(id), 10)
}
