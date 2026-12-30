package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Agent-Field/codeaf/internal/agyagent"
	"github.com/Agent-Field/codeaf/internal/agymodel"
	"github.com/Agent-Field/codeaf/internal/appwire"
	"github.com/Agent-Field/codeaf/internal/guard"
)

// agyStatusTTL is how long one reading of agy's sign-in is shown before it is
// read again, for the reason claudeStatusTTL gives.
const agyStatusTTL = time.Minute

var agyStatusCache struct {
	sync.Mutex
	at      time.Time
	status  agyagent.Status
	reading bool
}

// agyStatus is the cached reading of agy's sign-in on the machine this engine
// runs on, and whether there is one yet. A listing never waits for agy: the
// reading is taken in the background, as [appBackend.claudeStatus] explains.
func (b *appBackend) agyStatus() (agyagent.Status, bool) {
	agyStatusCache.Lock()
	defer agyStatusCache.Unlock()
	known := !agyStatusCache.at.IsZero()
	if known && time.Since(agyStatusCache.at) < agyStatusTTL {
		return agyStatusCache.status, true
	}
	if !agyStatusCache.reading {
		agyStatusCache.reading = true
		guard.Go("app/antigravity-status", b.readAgyStatus)
	}
	return agyStatusCache.status, known
}

// readAgyStatus takes one reading and says the row changed.
func (b *appBackend) readAgyStatus() {
	keepAgyStatus(agyagent.ReadStatus(context.Background()))
	if b.emit != nil {
		b.providerIDChanged(agymodel.ID, "")
	}
}

// agyStatusNow reads the sign-in again and waits for it, for a person who has
// just pressed Check.
func (b *appBackend) agyStatusNow() agyagent.Status {
	status := agyagent.ReadStatus(context.Background())
	agyStatusCache.Lock()
	defer agyStatusCache.Unlock()
	agyStatusCache.status, agyStatusCache.at = status, time.Now()
	return status
}

func (b *appBackend) forgetAgyStatus() {
	agyStatusCache.Lock()
	defer agyStatusCache.Unlock()
	agyStatusCache.at = time.Time{}
}

// antigravityRowPlan is the row's plan before and after a reading: with none
// yet, a program that is not there is said at once, and one that is there
// says nothing until its sign-in is read.
func antigravityRowPlan(status agyagent.Status, known bool) string {
	if known {
		return antigravityPlanWord(status)
	}
	if _, err := agyagent.Binary(); err != nil {
		return antigravityPlanWord(agyagent.Status{})
	}
	return ""
}

// antigravityPlanWord is the provider row's plan: how the installed agy is
// signed in, in agy's own words for it.
func antigravityPlanWord(status agyagent.Status) string {
	switch {
	case !status.Installed:
		return "not installed on this computer"
	case !status.LoggedIn:
		return "installed, not signed in"
	}
	return status.Method
}

// antigravityCheck answers keys.check for Antigravity: whether it can be
// connected now, and the models the account lists.
func antigravityCheck(ctx context.Context, status agyagent.Status) appwire.KeyCheck {
	switch {
	case !status.Installed:
		_, err := agyagent.Binary()
		return appwire.KeyCheck{OK: false, Message: err.Error()}
	case !status.LoggedIn:
		return appwire.KeyCheck{OK: false, Message: "Antigravity is installed but not signed in: run `agy login` and sign in"}
	}
	models, err := agymodel.Models(ctx)
	if err != nil {
		return appwire.KeyCheck{OK: false, Message: err.Error()}
	}
	found := "Found agy"
	if status.Version != "" {
		found += " " + status.Version
	}
	check := appwire.KeyCheck{OK: true, Message: strings.Join(claudeWords(found, "signed in", status.Method), " · ")}
	for _, m := range models {
		check.Models = append(check.Models, appwire.Model{ID: m.ID, Name: m.Name, Provider: agymodel.ID})
	}
	return check
}

// keepAgyStatus stores one reading and ends the background read.
func keepAgyStatus(status agyagent.Status) {
	agyStatusCache.Lock()
	defer agyStatusCache.Unlock()
	agyStatusCache.status, agyStatusCache.at, agyStatusCache.reading = status, time.Now(), false
}
