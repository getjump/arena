package bench

import (
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"unsafe"

	"github.com/getjump/arena"
)

type record struct {
	ID      int64
	Score   float64
	Name    string
	Tags    []int32
	Payload []byte
}

type recordOff struct {
	ID         int64
	Score      float64
	name0      uint32
	name1      uint32
	tag0, tag1 uint32
	pay0, pay1 uint32
}

type wire struct {
	id      int64
	score   float64
	name    []byte
	tags    []int32
	payload []byte
}

const recordsPerRequest = 256

func makeWire() []wire {
	r := rand.New(rand.NewPCG(3, 4))
	w := make([]wire, recordsPerRequest)
	for i := range w {
		name := make([]byte, 8+r.IntN(41))
		for j := range name {
			name[j] = byte('a' + r.IntN(26))
		}
		tags := make([]int32, r.IntN(7))
		for j := range tags {
			tags[j] = r.Int32N(1000)
		}
		payload := make([]byte, 16+r.IntN(241))
		for j := range payload {
			payload[j] = byte(r.IntN(256))
		}
		w[i] = wire{int64(i), float64(i) / 3, name, tags, payload}
	}
	return w
}

func digest(id int64, name int, tags []int32, payload []byte) int64 {
	s := id + int64(name)
	for _, t := range tags {
		s += int64(t)
	}
	if len(payload) > 0 {
		s += int64(payload[0]) + int64(payload[len(payload)-1])
	}
	return s
}

func BenchmarkRecords(b *testing.B) {
	src := makeWire()
	var want int64
	for _, w := range src {
		want += digest(w.id, len(w.name), w.tags, w.payload)
	}
	verify := func(got int64) {
		if got != want {
			panic(fmt.Sprintf("digest %d, want %d", got, want))
		}
	}
	type offScratch struct {
		recs    []recordOff
		names   []byte
		tags    []int32
		payload []byte
	}
	recPool := sync.Pool{New: func() any { return new([]record) }}
	type fieldScratch struct {
		recs  []record
		bytes []byte
		tags  []int32
	}
	fieldPool := sync.Pool{New: func() any { return new(fieldScratch) }}
	offPool := sync.Pool{New: func() any { return new(offScratch) }}
	cases := []struct {
		name string
		req  func()
	}{
		{"go", func() {
			recs := make([]record, 0, len(src))
			for _, w := range src {
				recs = append(recs, record{
					ID: w.id, Score: w.score, Name: string(w.name),
					Tags: append([]int32(nil), w.tags...), Payload: append([]byte(nil), w.payload...),
				})
			}
			var sum int64
			for i := range recs {
				r := &recs[i]
				sum += digest(r.ID, len(r.Name), r.Tags, r.Payload)
			}
			verify(sum)
		}},
		{"go-pooled-records", func() {
			p := recPool.Get().(*[]record)
			recs := (*p)[:0]
			for _, w := range src {
				recs = append(recs, record{
					ID: w.id, Score: w.score, Name: string(w.name),
					Tags: append([]int32(nil), w.tags...), Payload: append([]byte(nil), w.payload...),
				})
			}
			var sum int64
			for i := range recs {
				r := &recs[i]
				sum += digest(r.ID, len(r.Name), r.Tags, r.Payload)
			}
			verify(sum)
			clear(recs)
			*p = recs
			recPool.Put(p)
		}},
		{"offsets-by-hand", func() {
			s := offPool.Get().(*offScratch)
			s.recs, s.names, s.tags, s.payload = s.recs[:0], s.names[:0], s.tags[:0], s.payload[:0]
			for _, w := range src {
				r := recordOff{ID: w.id, Score: w.score}
				r.name0 = uint32(len(s.names))
				s.names = append(s.names, w.name...)
				r.name1 = uint32(len(s.names))
				r.tag0 = uint32(len(s.tags))
				s.tags = append(s.tags, w.tags...)
				r.tag1 = uint32(len(s.tags))
				r.pay0 = uint32(len(s.payload))
				s.payload = append(s.payload, w.payload...)
				r.pay1 = uint32(len(s.payload))
				s.recs = append(s.recs, r)
			}
			var sum int64
			for i := range s.recs {
				r := &s.recs[i]
				sum += digest(r.ID, int(r.name1-r.name0), s.tags[r.tag0:r.tag1], s.payload[r.pay0:r.pay1])
			}
			verify(sum)
			offPool.Put(s)
		}},
		{"fields-by-hand", func() {
			sc := fieldPool.Get().(*fieldScratch)
			recs, bytes, tags := sc.recs[:0], sc.bytes[:0], sc.tags[:0]
			for _, w := range src {
				n0 := len(bytes)
				bytes = append(bytes, w.name...)
				p0 := len(bytes)
				bytes = append(bytes, w.payload...)
				t0 := len(tags)
				tags = append(tags, w.tags...)
				recs = append(recs, record{
					ID: w.id, Score: w.score, Name: unsafe.String(&bytes[n0], p0-n0),
					Tags: tags[t0:len(tags):len(tags)], Payload: bytes[p0:len(bytes):len(bytes)],
				})
			}
			var sum int64
			for i := range recs {
				r := &recs[i]
				sum += digest(r.ID, len(r.Name), r.Tags, r.Payload)
			}
			verify(sum)
			clear(recs)
			sc.recs, sc.bytes, sc.tags = recs, bytes, tags
			fieldPool.Put(sc)
		}},
		{"arena-fields", func() {
			a := getArena()
			p := recPool.Get().(*[]record)
			recs := (*p)[:0]
			for _, w := range src {
				recs = append(recs, record{
					ID: w.id, Score: w.score, Name: a.StringFromBytes(w.name),
					Tags: arena.Clone(a, w.tags), Payload: arena.Clone(a, w.payload),
				})
			}
			var sum int64
			for i := range recs {
				r := &recs[i]
				sum += digest(r.ID, len(r.Name), r.Tags, r.Payload)
			}
			verify(sum)
			clear(recs)
			*p = recs
			recPool.Put(p)
			putArena(a)
		}},
	}
	withLive(b, func(b *testing.B) {
		for _, c := range cases {
			b.Run(c.name, func(b *testing.B) {
				serve(b, func() func() { return c.req })
			})
		}
	})
}
