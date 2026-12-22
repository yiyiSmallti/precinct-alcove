package app

import (
	"context"
	"errors"
	"time"

	"github.com/yiyiSmallti/precinct-alcove/internal/core/sched"
)

// placeFull is placeCard finding a running card's next device or executor
// at its limit, before anything was started there.
type placeFull struct {
	job, lease, device, executor string
	err                          error
}

func (e *placeFull) Error() string { return e.err.Error() }
func (e *placeFull) Unwrap() error { return e.err }

// awaitPlace queues the card for the place err says is full, and answers
// again once it has it: the caller then does its work from the start.
// Any other err, and none, comes back as it is. The board shows the card queued with
// why. Callers hold no lock: stopping the card must stay possible.
func (a *App) awaitPlace(ctx context.Context, err error) (again bool, _ error) {
	var full *placeFull
	if !errors.As(err, &full) {
		return false, err
	}
	db, err := a.Scheduler()
	if err != nil {
		return false, err
	}
	asked := false
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		t, _ := db.Get(full.job)
		switch {
		case t.Active().Lease != full.lease:
			return false, errCard("这张卡片已经停下")
		case t.Want != nil: // waiting, or another call of the card is
		case asked:
			return true, nil
		default:
			_, err := db.Await(queuedMsgID(), full.job, full.lease, full.device, full.executor)
			switch {
			case err == nil:
				asked = true
			case !errors.Is(err, sched.ErrStorage):
				return false, err
			}
		}
		select {
		case <-ctx.Done():
			if asked {
				// Nobody is left to use the place.
				_, err := db.Await(queuedMsgID(), full.job, full.lease, "", "")
				if err != nil && !errors.Is(err, sched.ErrState) && !errors.Is(err, sched.ErrLease) {
					a.scheduleError(err)
				}
			}
			return false, ctx.Err()
		case <-tick.C:
		}
	}
}
