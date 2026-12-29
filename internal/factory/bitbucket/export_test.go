package bitbucket

import "time"

// SetMergeWait shortens how long and how often a queued merge is polled, so a
// test does not wait out the real minutes.
func SetMergeWait(every, limit time.Duration) (restore func()) {
	oldEvery, oldLimit := mergePollEvery, mergeWaitLimit
	mergePollEvery, mergeWaitLimit = every, limit
	return func() { mergePollEvery, mergeWaitLimit = oldEvery, oldLimit }
}
