package tui

import (
	"time"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/settings"
)

// accountsMsg carries the full set of accounts discovered across every
// registered provider, delivered once at startup.
type accountsMsg struct {
	accounts []model.Account
}

// resourcesMsg carries one account's freshly-fetched resource snapshot,
// or an error if the fetch failed.
type resourcesMsg struct {
	account   model.Account
	resources []model.Resource
	err       error
	fetchedAt time.Time
	gen       int // Model.scanGen when the fetch started

	diff    *model.Diff // changes since the previous scan of the same scope, if any
	saveErr error       // the snapshot could not be persisted
}

// settingsSavedMsg reports the outcome of persisting the settings page's
// draft; settings is what was saved.
type settingsSavedMsg struct {
	settings settings.Settings
	err      error
}
