package arena

import (
	"runtime"
	"sync"
	"testing"
)

func TestPoolReusesAcrossGC(t *testing.T) {
	p := NewPool(Options{}, 2)
	defer p.Close()
	a := p.Get()
	*Alloc[int64](a) = 7
	p.Put(a)
	runtime.GC()
	runtime.GC()
	b := p.Get()
	if b != a {
		t.Fatal("pooled arena was not reused after GC")
	}
	if st := b.Stats(); st.Used != 0 {
		t.Fatalf("arena not reset: %+v", st)
	}
	p.Put(b)
}

func TestPoolBoundAndClose(t *testing.T) {
	p := NewPool(Options{}, 1)
	a, b := p.Get(), p.Get()
	_ = Alloc[int64](a)
	_ = Alloc[int64](b)
	p.Put(a)
	p.Put(b)
	if p.idle() != 1 {
		t.Fatalf("pool holds %d arenas, max 1", p.idle())
	}
	p.Close()
	c := p.Get()
	_ = Alloc[int64](c)
	p.Put(c)
	if p.idle() != 0 {
		t.Fatal("closed pool kept an arena")
	}
}

func TestPoolRejectsForeignArena(t *testing.T) {
	p := NewPool(Options{}, 1)
	defer func() {
		if recover() == nil {
			t.Fatal("Put of an arena with other options did not panic")
		}
	}()
	p.Put(New(Options{ChunkSize: 1 << 20}))
}

func TestPoolConcurrent(t *testing.T) {
	p := NewPool(Options{ChunkSize: 4096}, 4)
	defer p.Close()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 2000 {
				a := p.Get()
				s := MakeSlice[int64](a, 16, 16)
				for j := range s {
					if s[j] != 0 {
						panic("pooled arena returned dirty memory")
					}
					s[j] = int64(i)
				}
				p.Put(a)
			}
		}()
	}
	wg.Wait()
}

func (p *Pool) idle() int {
	n := 0
	for i := range p.shards {
		sh := &p.shards[i]
		sh.mu.Lock()
		n += len(sh.free)
		sh.mu.Unlock()
	}
	return n
}
