package arena

import (
	"math/rand/v2"
	"runtime"
	"sync"
	"sync/atomic"
)

const cacheLinePad = 128

type poolShard struct {
	_    [cacheLinePad]byte
	mu   sync.Mutex
	free []*Arena
	max  int
	_    [cacheLinePad]byte
}

// Pool keeps reset arenas for reuse. Unlike sync.Pool it keeps them across
// GC cycles. It is safe for concurrent use.
type Pool struct {
	opts   Options
	closed atomic.Bool
	shards []poolShard
}

// NewPool returns a Pool of arenas created with opts that keeps at most limit
// idle arenas.
func NewPool(opts Options, limit int) *Pool {
	if limit < 0 {
		panic("arena: NewPool: negative max")
	}
	n := max(1, min(runtime.GOMAXPROCS(0), limit))
	p := &Pool{opts: opts, shards: make([]poolShard, n)}
	for i := range p.shards {
		p.shards[i].max = limit / n
		if i < limit%n {
			p.shards[i].max++
		}
	}
	return p
}

// Get returns an idle arena or a new one.
func (p *Pool) Get() *Arena {
	n := uint32(len(p.shards))
	start := rand.Uint32N(n)
	var busy uint64
	for i := range n {
		k := (start + i) % n
		if a, ok := p.pop(&p.shards[k], false); a != nil {
			return a
		} else if !ok && k < 64 {
			busy |= 1 << k
		}
	}
	for k := uint32(0); busy != 0; k++ {
		if busy&(1<<k) == 0 {
			continue
		}
		busy &^= 1 << k
		if a, _ := p.pop(&p.shards[k], true); a != nil {
			return a
		}
	}
	return New(p.opts)
}

func (p *Pool) pop(sh *poolShard, wait bool) (*Arena, bool) {
	if wait {
		sh.mu.Lock()
	} else if !sh.mu.TryLock() {
		return nil, false
	}
	defer sh.mu.Unlock()
	k := len(sh.free)
	if k == 0 {
		return nil, true
	}
	a := sh.free[k-1]
	sh.free[k-1] = nil
	sh.free = sh.free[:k-1]
	return a, true
}

// Put resets a and keeps it for reuse, or frees it when the pool is full or
// closed. It panics if a was created with options different from the pool's.
// a must not be used after Put.
func (p *Pool) Put(a *Arena) {
	if a == nil {
		return
	}
	if a.opts != p.opts {
		panic("arena: Pool.Put of an arena with different options")
	}
	a.Reset()
	if !p.closed.Load() {
		n := uint32(len(p.shards))
		start := rand.Uint32N(n)
		for i := range n {
			if p.push(&p.shards[(start+i)%n], a, false) {
				return
			}
		}
		if p.push(&p.shards[start], a, true) {
			return
		}
	}
	a.Free()
}

func (p *Pool) push(sh *poolShard, a *Arena, wait bool) bool {
	if wait {
		sh.mu.Lock()
	} else if !sh.mu.TryLock() {
		return false
	}
	defer sh.mu.Unlock()
	if p.closed.Load() || len(sh.free) >= sh.max {
		return false
	}
	sh.free = append(sh.free, a)
	return true
}

// Close frees the idle arenas. Later Put calls free their arenas.
func (p *Pool) Close() {
	p.closed.Store(true)
	for i := range p.shards {
		sh := &p.shards[i]
		sh.mu.Lock()
		free := sh.free
		sh.free = nil
		sh.mu.Unlock()
		for _, a := range free {
			a.Free()
		}
	}
}
