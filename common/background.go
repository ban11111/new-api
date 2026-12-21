package common

import "sync"

// BackgroundJobs seals admission before a worker relinquishes ownership.
var BackgroundJobs JobGate

type JobGate struct {
	mu       sync.Mutex
	stopping bool
	active   sync.WaitGroup
}

func (g *JobGate) Begin() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopping {
		return false
	}
	g.active.Add(1)
	return true
}

func (g *JobGate) Done() { g.active.Done() }

func (g *JobGate) Drain() {
	g.mu.Lock()
	g.stopping = true
	g.mu.Unlock()
	g.active.Wait()
}
