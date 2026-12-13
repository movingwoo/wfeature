package armcore

import "time"

// GrantWorker runs one platform grant to its usual completion, sleep or
// instruction limit. A foreground owner can itself be inside a supervisor
// call waiting for a worker to release a monitor. Let that owner service
// the host while the worker is between quanta, without spending another
// grant, advancing guest time or entering the game concurrently.
func GrantWorker[G, E any](owner, worker *Thread, grants chan<- G, grant G, events <-chan E) E {
	if owner == nil || worker == nil || owner.ownerThread().yieldHook == nil {
		grants <- grant
		return <-events
	}
	yield := owner.ownerThread().yieldHook
	turn := make(chan struct{})
	// A supervisor call can be much shorter than a channel exchange.
	// Check back with the owner once per millisecond of worker execution.
	start := time.Now()
	worker.SetYieldHook(func() {
		if time.Since(start) < time.Millisecond {
			return
		}
		turn <- struct{}{}
		<-turn
		start = time.Now()
	})
	paused := false
	defer func() {
		worker.SetYieldHook(nil)
		if paused {
			// A panic in the owner must not leave a worker waiting for
			// a private turn when shutdown expects it on the grant channel.
			turn <- struct{}{}
			<-events
		}
	}()
	grants <- grant
	for {
		select {
		case event := <-events:
			yield()
			return event
		case <-turn:
			paused = true
			yield()
			paused = false
			turn <- struct{}{}
		}
	}
}
