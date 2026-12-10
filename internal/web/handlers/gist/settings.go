package gist

import (
	"strings"

	"github.com/thomiceli/opengist/internal/db"
	"github.com/thomiceli/opengist/internal/i18n"
	"github.com/thomiceli/opengist/internal/validator"
	"github.com/thomiceli/opengist/internal/web/context"
)

// GistSettings renders the per-gist settings page (visibility, archive, delete).
// It is owner-only (gated by the writePermission middleware). The actions
// themselves POST to the existing /visibility, /archive and /delete routes.
func GistSettings(ctx *context.Context) error {
	gist := ctx.GetData("gist").(*db.Gist)
	pushTarget, err := db.GetGistPushTarget(gist.ID)
	if err != nil {
		return ctx.ErrorRes(500, "Error loading push target", err)
	}
	displayTarget := normalizePushTarget(pushTarget)

	ctx.SetData("page", "settings")
	ctx.SetData("pushTarget", displayTarget)
	ctx.SetData("htmlTitle", gist.Title)
	return ctx.Html("gist_settings.html")
}

func normalizePushTarget(target *db.GistPushTarget) *db.GistPushTarget {
	if target == nil {
		return nil
	}
	display := *target
	display.RemoteURL = db.MaskGistPushRemoteURL(target.RemoteURL)
	return &display
}

func SavePushTarget(ctx *context.Context) error {
	gist := ctx.GetData("gist").(*db.Gist)
	dto := new(db.GistPushTargetDTO)
	if err := ctx.Bind(dto); err != nil {
		return ctx.ErrorRes(400, ctx.Tr("error.cannot-bind-data"), err)
	}
	dto.RemoteURL = strings.TrimSpace(dto.RemoteURL)
	if err := db.ValidateGistPushRemoteURL(dto.RemoteURL); err != nil {
		ctx.AddFlash(err.Error(), "error")
		return ctx.RedirectTo("/" + gist.User.Username + "/" + gist.Identifier() + "/settings")
	}
	if err := db.SaveGistPushTarget(gist.ID, dto.RemoteURL); err != nil {
		return ctx.ErrorRes(500, "Error saving push target", err)
	}

	ctx.AddFlash(ctx.Tr("flash.gist.push-target-saved"), "success")
	return ctx.RedirectTo("/" + gist.User.Username + "/" + gist.Identifier() + "/settings")
}

func RemovePushTarget(ctx *context.Context) error {
	gist := ctx.GetData("gist").(*db.Gist)
	if err := db.DeleteGistPushTarget(gist.ID); err != nil {
		return ctx.ErrorRes(500, "Error removing push target", err)
	}

	ctx.AddFlash(ctx.Tr("flash.gist.push-target-removed"), "success")
	return ctx.RedirectTo("/" + gist.User.Username + "/" + gist.Identifier() + "/settings")
}

func RetryPushTarget(ctx *context.Context) error {
	gist := ctx.GetData("gist").(*db.Gist)
	target, err := db.GetGistPushTarget(gist.ID)
	if err != nil {
		return ctx.ErrorRes(500, "Error loading push target", err)
	}
	if target == nil {
		return ctx.ErrorRes(404, "Push target not found", nil)
	}
	if err := db.EnqueueGistPush(target.GistID); err != nil {
		return ctx.ErrorRes(500, "Error queueing push target", err)
	}

	ctx.AddFlash(ctx.Tr("flash.gist.push-retry-queued"), "success")
	return ctx.RedirectTo("/" + gist.User.Username + "/" + gist.Identifier() + "/settings")
}

// EditMetadata updates a gist's title, URL path, description and topics without
// touching its files. Owner-only and blocked on archived gists (router guards).
func EditMetadata(ctx *context.Context) error {
	gist := ctx.GetData("gist").(*db.Gist)

	dto := new(db.GistMetadataDTO)
	if err := ctx.Bind(dto); err != nil {
		return ctx.ErrorRes(400, ctx.Tr("error.cannot-bind-data"), err)
	}
	if err := ctx.Validate(dto); err != nil {
		ctx.AddFlash(validator.ValidationMessages(&err, ctx.GetData("locale").(*i18n.Locale)), "error")
		return ctx.RedirectTo("/" + gist.User.Username + "/" + gist.Identifier() + "/settings")
	}

	dto.ToExistingGist(gist)
	if err := gist.Update(); err != nil {
		return ctx.ErrorRes(500, "Error updating this gist", err)
	}
	gist.AddInIndex()

	ctx.AddFlash(ctx.Tr("flash.gist.updated"), "success")
	return ctx.RedirectTo("/" + gist.User.Username + "/" + gist.Identifier())
}
