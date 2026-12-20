package provider

import (
	"errors"
	"os/exec"

	"github.com/steamedeo/cloudlume/internal/model"
)

// ErrLoginExpired is returned (wrapped) by FetchResources when the user has
// to log in again before the account can be read.
var ErrLoginExpired = errors.New("login expired")

// Loginer is optionally implemented by providers whose accounts can need a
// browser login. The provider's own tool does the login and stores the
// result; cloudlume only starts it.
type Loginer interface {
	// LoginCommand is the program that logs in to account. It may ask
	// questions and print instructions, so it needs the terminal.
	LoginCommand(account model.Account) (*exec.Cmd, error)

	// LoginGroup names the login account uses, or is "" if it uses none.
	// One login covers every account of the same group.
	LoginGroup(account model.Account) string
}

// LoginerFor returns what logs in to account, or nil.
func LoginerFor(ps []Provider, account model.Account) Loginer {
	for _, p := range ps {
		if l, ok := p.(Loginer); ok && p.Name() == account.Provider && l.LoginGroup(account) != "" {
			return l
		}
	}
	return nil
}
