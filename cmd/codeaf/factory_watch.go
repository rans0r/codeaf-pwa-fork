package main

import (
	"context"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory/store"
	"github.com/Agent-Field/codeaf/internal/factory/watch"
	"github.com/Agent-Field/codeaf/internal/session"
)

// watchActor is who a watch change made in this computer's chat is recorded
// as, the word the record uses for an approval made at this computer.
const watchActor = "computer"

// storeWatchDoor is the chat's door onto this computer's factory watches.
type storeWatchDoor struct{ st *store.Store }

// watchDoor is the door onto st's watches, or nil (no `factory_watch`) with
// no floor.
func watchDoor(st *store.Store) session.WatchDoor {
	if st == nil {
		return nil
	}
	return storeWatchDoor{st: st}
}

func (d storeWatchDoor) Watches(context.Context) ([]watch.Watch, error) { return d.st.Watches() }

func (d storeWatchDoor) SaveWatch(_ context.Context, w watch.Watch) (watch.Watch, error) {
	return d.st.SaveWatch(w, watchActor, time.Now())
}

func (d storeWatchDoor) DeleteWatch(_ context.Context, id string) error {
	return d.st.DeleteWatch(id, watchActor, time.Now())
}

func (d storeWatchDoor) BitbucketRepos(context.Context) ([]string, error) {
	return watchedBitbucketRepos(d.st), nil
}
