package notification

import (
	"errors"
	"strconv"

	"gorm.io/gorm"

	"github.com/thomiceli/opengist/internal/db"
	"github.com/thomiceli/opengist/internal/web/context"
	"github.com/thomiceli/opengist/internal/web/handlers"
)

const perPage = 30

func List(ctx *context.Context) error {
	page := handlers.GetPage(ctx)
	if page < 1 {
		page = 1
	}

	showArchived := ctx.QueryParam("archived") == "1"
	notifications, err := db.GetNotifications(ctx.User.ID, showArchived, page, perPage)
	if err != nil {
		return ctx.ErrorRes(500, "Error getting notifications", err)
	}

	if err = handlers.Paginate(ctx, notifications, page, perPage, "notifications", "-/notifications", 2, &handlers.PaginationParams{
		Archived: archivedParam(showArchived),
	}); err != nil {
		return ctx.ErrorRes(404, ctx.Tr("error.page-not-found"), nil)
	}

	ctx.SetData("currentPage", "notifications")
	ctx.SetData("showArchivedNotifications", showArchived)
	ctx.SetData("htmlTitle", ctx.Tr("notification.title"))
	return ctx.Html("notifications.html")
}

func archivedParam(showArchived bool) string {
	if showArchived {
		return "1"
	}
	return ""
}

func Open(ctx *context.Context) error {
	notification, err := notificationForCurrentUser(ctx)
	if err != nil {
		return err
	}

	if err = notification.MarkRead(); err != nil {
		return ctx.ErrorRes(500, "Error marking notification as read", err)
	}

	redirectTo := notification.NotificationURL()
	if redirectTo == "" {
		redirectTo = "/-/notifications"
	}
	return ctx.RedirectTo(redirectTo)
}

func Read(ctx *context.Context) error {
	notification, err := notificationForCurrentUser(ctx)
	if err != nil {
		return err
	}

	if err = notification.MarkRead(); err != nil {
		return ctx.ErrorRes(500, "Error marking notification as read", err)
	}
	return redirectBack(ctx)
}

func Archive(ctx *context.Context) error {
	notification, err := notificationForCurrentUser(ctx)
	if err != nil {
		return err
	}

	if err = notification.SetArchived(true); err != nil {
		return ctx.ErrorRes(500, "Error archiving notification", err)
	}
	return redirectBack(ctx)
}

func Unarchive(ctx *context.Context) error {
	notification, err := notificationForCurrentUser(ctx)
	if err != nil {
		return err
	}

	if err = notification.SetArchived(false); err != nil {
		return ctx.ErrorRes(500, "Error unarchiving notification", err)
	}
	return redirectBack(ctx)
}

func ReadAll(ctx *context.Context) error {
	if err := db.MarkAllNotificationsRead(ctx.User.ID); err != nil {
		return ctx.ErrorRes(500, "Error marking notifications as read", err)
	}
	return redirectBack(ctx)
}

func ArchiveAll(ctx *context.Context) error {
	if err := db.ArchiveAllNotifications(ctx.User.ID); err != nil {
		return ctx.ErrorRes(500, "Error archiving notifications", err)
	}
	return redirectBack(ctx)
}

func notificationForCurrentUser(ctx *context.Context) (*db.Notification, error) {
	id, err := strconv.ParseUint(ctx.Param("id"), 10, 64)
	if err != nil {
		return nil, ctx.ErrorRes(404, ctx.Tr("error.page-not-found"), nil)
	}

	notification, err := db.GetNotificationForUser(uint(id), ctx.User.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ctx.ErrorRes(404, ctx.Tr("error.page-not-found"), nil)
	}
	if err != nil {
		return nil, ctx.ErrorRes(500, "Error getting notification", err)
	}
	return notification, nil
}

func redirectBack(ctx *context.Context) error {
	redirectTo := "/-/notifications"
	if ctx.QueryParam("archived") == "1" {
		redirectTo += "?archived=1"
	}
	return ctx.RedirectTo(redirectTo)
}
