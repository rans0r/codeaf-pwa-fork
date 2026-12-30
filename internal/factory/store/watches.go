package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Agent-Field/codeaf/internal/factory"
	"github.com/Agent-Field/codeaf/internal/factory/route"
	"github.com/Agent-Field/codeaf/internal/factory/watch"
)

// watchesFile keeps the factory's watches ([watch.Watch]). It is not a
// number, so [Store.List] never reads it as a job.
const watchesFile = "factory-watches.json"

// ErrNoWatch is a change to a watch the factory does not keep.
var ErrNoWatch = errors.New("the factory keeps no watch with that id")

type keptWatches struct {
	Watches []watch.Watch `json:"watches"`
}

// Watches are the factory's watches, oldest first. A factory that was never
// given one answers none. A file that cannot be read is an error, never an
// empty list: a list that silently vanished would stop filing work the
// person asked for, with nothing to say so.
func (st *Store) Watches() ([]watch.Watch, error) {
	raw, err := os.ReadFile(filepath.Join(st.root, watchesFile))
	if errors.Is(err, os.ErrNotExist) {
		return []watch.Watch{}, nil
	}
	if err != nil {
		return nil, err
	}
	var kept keptWatches
	if err := json.Unmarshal(raw, &kept); err != nil {
		return nil, errors.New("the factory's watches file cannot be read")
	}
	if kept.Watches == nil {
		kept.Watches = []watch.Watch{}
	}
	return kept.Watches, nil
}

// SaveWatch keeps w, a new watch or a change to one the factory keeps (by
// its id), checked whole by [watch.Clean], and answers what was kept. Its
// routing rule ([watch.Watch.Rule]) is written first, at the top of the
// routing table, so the rule a job is started by never trails the watch that
// files it; a Backlog watch's rule is removed.
func (st *Store) SaveWatch(w watch.Watch, by string, now time.Time) (watch.Watch, error) {
	w, err := watch.Clean(w)
	if err != nil {
		return w, err
	}
	err = st.underLock(filepath.Join(st.root, "factory-watches.lock"), func() error {
		all, err := st.Watches()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(have watch.Watch) bool { return have.ID == w.ID })
		if i < 0 && len(all) >= watch.Most {
			return fmt.Errorf("a factory keeps at most %d watches", watch.Most)
		}
		for _, have := range all {
			if have.ID != w.ID && strings.EqualFold(have.Name, w.Name) {
				return fmt.Errorf("a watch is already called %q", have.Name)
			}
		}
		if i >= 0 {
			w.Made = all[i].Made
		} else {
			w.Made = now
		}
		w.Changed = now
		if err := st.setWatchRule(w.ID, w, by, now); err != nil {
			return err
		}
		if i >= 0 {
			all[i] = w
		} else {
			all = append(all, w)
		}
		return st.writeWatches(all)
	})
	return w, err
}

// DeleteWatch removes the watch called id and its routing rule. Jobs it
// already filed keep running what it decided for them.
func (st *Store) DeleteWatch(id, by string, now time.Time) error {
	return st.underLock(filepath.Join(st.root, "factory-watches.lock"), func() error {
		all, err := st.Watches()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(have watch.Watch) bool { return have.ID == id })
		if i < 0 {
			return ErrNoWatch
		}
		if err := st.setWatchRule(id, watch.Watch{}, by, now); err != nil {
			return err
		}
		return st.writeWatches(slices.Delete(all, i, i+1))
	})
}

// setWatchRule puts w's routing rule at the top of the table in place of
// the rule kept for id, or removes that rule when w needs none.
func (st *Store) setWatchRule(id string, w watch.Watch, by string, now time.Time) error {
	rules, err := st.Routes()
	if err != nil {
		return err
	}
	name := watch.RuleName(id)
	next := slices.DeleteFunc(slices.Clone(rules), func(r route.Rule) bool { return strings.EqualFold(r.Name, name) })
	if rule, ok := w.Rule(); ok {
		next = append([]route.Rule{rule}, next...)
	}
	if slices.EqualFunc(next, rules, func(a, b route.Rule) bool { return a.Name == b.Name && a.Then == b.Then }) {
		return nil
	}
	at := now
	_, err = st.SetRoutes(next, factory.RulesChange{ChangedBy: by, ChangedAt: &at}, &rules)
	return err
}

func (st *Store) writeWatches(all []watch.Watch) error {
	raw, err := json.MarshalIndent(keptWatches{Watches: all}, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(st.root, watchesFile), append(raw, '\n'))
}
