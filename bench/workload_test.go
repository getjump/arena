package bench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/getjump/arena"
)

var liveLevels = []int{0, 256}

func withLive(b *testing.B, run func(b *testing.B)) {
	for _, mb := range liveLevels {
		b.Run(fmt.Sprintf("live=%dMB", mb), func(b *testing.B) {
			setBallast(mb)
			defer setBallast(0)
			run(b)
		})
	}
}

func serve(b *testing.B, worker func() func()) {
	var mu sync.Mutex
	var all []int64
	b.ReportAllocs()
	measure(b, func() {
		b.RunParallel(func(pb *testing.PB) {
			req := worker()
			lat := make([]int64, 0, 1<<13)
			for i := 0; pb.Next(); i++ {
				t := time.Now()
				req()
				d := int64(time.Since(t))
				if len(lat) < cap(lat) {
					lat = append(lat, d)
				} else {
					lat[i&(cap(lat)-1)] = d
				}
			}
			mu.Lock()
			all = append(all, lat...)
			mu.Unlock()
		})
	})
	if len(all) == 0 {
		return
	}
	slices.Sort(all)
	at := func(q float64) float64 { return float64(all[min(len(all)-1, int(q*float64(len(all))))]) }
	b.ReportMetric(at(0.50), "p50-ns")
	b.ReportMetric(at(0.99), "p99-ns")
	b.ReportMetric(at(0.999), "p999-ns")
}

var arenaOpts = arena.Options{ChunkSize: 1 << 20}

var arenas = arena.NewPool(arenaOpts, 64)

func getArena() *arena.Arena { return arenas.Get() }

func putArena(a *arena.Arena) { arenas.Put(a) }

type stackPool[T any] struct {
	mu   sync.Mutex
	free [][]T
}

func (p *stackPool[T]) get() []T {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(p.free)
	if n == 0 {
		return nil
	}
	s := p.free[n-1]
	p.free = p.free[:n-1]
	return s[:0]
}

func (p *stackPool[T]) put(s []T) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.free) < 64 {
		p.free = append(p.free, s)
	}
}

var syncArenas = sync.Pool{New: func() any { return arena.New(arenaOpts) }}

func getSyncArena() *arena.Arena { return syncArenas.Get().(*arena.Arena) }

func putSyncArena(a *arena.Arena) {
	a.Reset()
	syncArenas.Put(a)
}

type tnode struct{ left, right *tnode }

func makeTree(d int) *tnode {
	if d == 0 {
		return &tnode{}
	}
	return &tnode{makeTree(d - 1), makeTree(d - 1)}
}

func (t *tnode) check() int {
	if t.left == nil {
		return 1
	}
	return 1 + t.left.check() + t.right.check()
}

var tnodes = sync.Pool{New: func() any { return new(tnode) }}

func makePooledTree(d int) *tnode {
	t := tnodes.Get().(*tnode)
	if d == 0 {
		t.left, t.right = nil, nil
		return t
	}
	t.left, t.right = makePooledTree(d-1), makePooledTree(d-1)
	return t
}

func releaseTree(t *tnode) {
	if t.left != nil {
		releaseTree(t.left)
		releaseTree(t.right)
	}
	tnodes.Put(t)
}

type itnode struct{ left, right int32 }

func makeITree(s []itnode, d int) ([]itnode, int32) {
	if d == 0 {
		return append(s, itnode{-1, -1}), int32(len(s))
	}
	s, l := makeITree(s, d-1)
	s, r := makeITree(s, d-1)
	return append(s, itnode{l, r}), int32(len(s))
}

func checkITree(s []itnode, i int32) int {
	if s[i].left < 0 {
		return 1
	}
	return 1 + checkITree(s, s[i].left) + checkITree(s, s[i].right)
}

const treeDepth = 12

var treeStack stackPool[itnode]

type typedSlab[T any] struct {
	chunks [][]T
	cur    int
}

func (s *typedSlab[T]) new() *T {
	if s.cur == len(s.chunks) {
		s.chunks = append(s.chunks, make([]T, 0, 4096))
	}
	c := &s.chunks[s.cur]
	if len(*c) == cap(*c) {
		s.cur++
		return s.new()
	}
	*c = (*c)[:len(*c)+1]
	return &(*c)[len(*c)-1]
}

func (s *typedSlab[T]) reset() {
	for i := range s.chunks[:min(s.cur+1, len(s.chunks))] {
		clear(s.chunks[i])
		s.chunks[i] = s.chunks[i][:0]
	}
	s.cur = 0
}

func makeSlabTree(s *typedSlab[tnode], d int) *tnode {
	t := s.new()
	if d > 0 {
		t.left, t.right = makeSlabTree(s, d-1), makeSlabTree(s, d-1)
	}
	return t
}

var tnodeSlabs = sync.Pool{New: func() any { return new(typedSlab[tnode]) }}

func BenchmarkBinaryTrees(b *testing.B) {
	const want = 1<<(treeDepth+1) - 1
	verify := func(n int) {
		if n != want {
			panic(fmt.Sprintf("tree has %d nodes, want %d", n, want))
		}
	}
	slicePool := sync.Pool{New: func() any { return new([]itnode) }}
	cases := []struct {
		name string
		req  func()
	}{
		{"go-new", func() { verify(makeTree(treeDepth).check()) }},
		{"sync.Pool-nodes", func() {
			t := makePooledTree(treeDepth)
			verify(t.check())
			releaseTree(t)
		}},
		{"typed-slab-pointers", func() {
			s := tnodeSlabs.Get().(*typedSlab[tnode])
			verify(makeSlabTree(s, treeDepth).check())
			s.reset()
			tnodeSlabs.Put(s)
		}},
		{"go-slice", func() {
			s, root := makeITree(make([]itnode, 0, want), treeDepth)
			verify(checkITree(s, root))
		}},
		{"mutex-stack-slice", func() {
			s, root := makeITree(slices.Grow(treeStack.get(), want), treeDepth)
			verify(checkITree(s, root))
			treeStack.put(s)
		}},
		{"sync.Pool-slice", func() {
			p := slicePool.Get().(*[]itnode)
			s, root := makeITree((*p)[:0], treeDepth)
			verify(checkITree(s, root))
			*p = s
			slicePool.Put(p)
		}},
		{"arena", func() {
			a := getArena()
			s, root := makeITree(arena.MakeSlice[itnode](a, 0, want), treeDepth)
			verify(checkITree(s, root))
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

const (
	kNull uint8 = iota
	kFalse
	kTrue
	kNum
	kStr
	kArr
	kObj
)

type inode struct {
	num         float64
	key0, key1  uint32
	s0, s1      uint32
	first, next int32
	kind        uint8
}

type idom struct {
	src   []byte
	pos   int
	nodes []inode
	grow  func([]inode) []inode
}

func (d *idom) ws() {
	for d.pos < len(d.src) && d.src[d.pos] <= ' ' {
		d.pos++
	}
}

func (d *idom) push(n inode) int32 {
	if len(d.nodes) == cap(d.nodes) {
		d.nodes = d.grow(d.nodes)
	}
	d.nodes = append(d.nodes, n)
	return int32(len(d.nodes) - 1)
}

func scanString(src []byte, pos int) (s0, s1, end int) {
	i := pos + 1
	for src[i] != '"' {
		if src[i] == '\\' {
			i++
		}
		i++
	}
	return pos + 1, i, i + 1
}

func scanNumber(src []byte, pos int) int {
	for pos < len(src) {
		switch c := src[pos]; {
		case c >= '0' && c <= '9', c == '-', c == '+', c == '.', c == 'e', c == 'E':
			pos++
		default:
			return pos
		}
	}
	return pos
}

func (d *idom) container(kind uint8, end byte) int32 {
	d.pos++
	self := d.push(inode{kind: kind, first: -1, next: -1})
	prev := int32(-1)
	d.ws()
	if d.src[d.pos] == end {
		d.pos++
		return self
	}
	for {
		d.ws()
		var k0, k1 int
		if kind == kObj {
			k0, k1, d.pos = scanString(d.src, d.pos)
			d.ws()
			d.pos++
		}
		child := d.value()
		d.nodes[child].key0, d.nodes[child].key1 = uint32(k0), uint32(k1)
		if prev < 0 {
			d.nodes[self].first = child
		} else {
			d.nodes[prev].next = child
		}
		prev = child
		d.ws()
		c := d.src[d.pos]
		d.pos++
		if c == end {
			return self
		}
	}
}

func (d *idom) value() int32 {
	d.ws()
	switch d.src[d.pos] {
	case '{':
		return d.container(kObj, '}')
	case '[':
		return d.container(kArr, ']')
	case '"':
		s0, s1, end := scanString(d.src, d.pos)
		d.pos = end
		return d.push(inode{kind: kStr, s0: uint32(s0), s1: uint32(s1), first: -1, next: -1})
	case 't':
		d.pos += 4
		return d.push(inode{kind: kTrue, first: -1, next: -1})
	case 'f':
		d.pos += 5
		return d.push(inode{kind: kFalse, first: -1, next: -1})
	case 'n':
		d.pos += 4
		return d.push(inode{kind: kNull, first: -1, next: -1})
	}
	end := scanNumber(d.src, d.pos)
	f, err := strconv.ParseFloat(unsafe.String(&d.src[d.pos], end-d.pos), 64)
	if err != nil {
		panic(err)
	}
	d.pos = end
	return d.push(inode{kind: kNum, num: f, first: -1, next: -1})
}

type sum struct {
	nodes, keys, strs int
	num               float64
}

func (s *sum) inode(ns []inode, i int32) {
	n := &ns[i]
	s.nodes++
	s.keys += int(n.key1 - n.key0)
	switch n.kind {
	case kNum:
		s.num += n.num
	case kStr:
		s.strs += int(n.s1 - n.s0)
	}
	for c := n.first; c >= 0; c = ns[c].next {
		s.inode(ns, c)
	}
}

type pnode struct {
	kind uint8
	num  float64
	key  string
	str  string
	kids []*pnode
}

type pdom struct {
	src []byte
	pos int
}

func (d *pdom) ws() {
	for d.pos < len(d.src) && d.src[d.pos] <= ' ' {
		d.pos++
	}
}

func (d *pdom) container(kind uint8, end byte) *pnode {
	d.pos++
	self := &pnode{kind: kind}
	d.ws()
	if d.src[d.pos] == end {
		d.pos++
		return self
	}
	for {
		d.ws()
		var key string
		if kind == kObj {
			k0, k1, e := scanString(d.src, d.pos)
			key, d.pos = string(d.src[k0:k1]), e
			d.ws()
			d.pos++
		}
		child := d.value()
		child.key = key
		self.kids = append(self.kids, child)
		d.ws()
		c := d.src[d.pos]
		d.pos++
		if c == end {
			return self
		}
	}
}

func (d *pdom) value() *pnode {
	d.ws()
	switch d.src[d.pos] {
	case '{':
		return d.container(kObj, '}')
	case '[':
		return d.container(kArr, ']')
	case '"':
		s0, s1, end := scanString(d.src, d.pos)
		d.pos = end
		return &pnode{kind: kStr, str: string(d.src[s0:s1])}
	case 't':
		d.pos += 4
		return &pnode{kind: kTrue}
	case 'f':
		d.pos += 5
		return &pnode{kind: kFalse}
	case 'n':
		d.pos += 4
		return &pnode{kind: kNull}
	}
	end := scanNumber(d.src, d.pos)
	f, err := strconv.ParseFloat(string(d.src[d.pos:end]), 64)
	if err != nil {
		panic(err)
	}
	d.pos = end
	return &pnode{kind: kNum, num: f}
}

func (s *sum) pnode(n *pnode) {
	s.nodes++
	s.keys += len(n.key)
	switch n.kind {
	case kNum:
		s.num += n.num
	case kStr:
		s.strs += len(n.str)
	}
	for _, c := range n.kids {
		s.pnode(c)
	}
}

func (s *sum) any(v any) {
	s.nodes++
	switch v := v.(type) {
	case float64:
		s.num += v
	case string:
		s.strs += len(v)
	case []any:
		for _, c := range v {
			s.any(c)
		}
	case map[string]any:
		for k, c := range v {
			s.keys += len(k)
			s.any(c)
		}
	}
}

func makeDocument(users int) []byte {
	var buf bytes.Buffer
	buf.WriteString("[")
	for i := range users {
		if i > 0 {
			buf.WriteString(",")
		}
		fmt.Fprintf(&buf, `{"id":%d,"name":"user-%d","email":"user%d@example.com","active":%t,"score":%d.25,`, i, i, i, i%3 == 0, i%97)
		fmt.Fprintf(&buf, `"tags":["t%d","t%d","t%d"],"address":{"city":"city-%d","zip":"%05d","geo":[%d.5,%d.5]},"history":[`, i%7, i%11, i%13, i%50, i*7, i%90, i%180)
		for j := range 5 {
			if j > 0 {
				buf.WriteString(",")
			}
			fmt.Fprintf(&buf, `{"t":%d,"v":%d,"note":null}`, 1700000000+i*10+j, j*i%1000)
		}
		buf.WriteString("]}")
	}
	buf.WriteString("]")
	return buf.Bytes()
}

var nodeStack stackPool[inode]

func BenchmarkJSONTree(b *testing.B) {
	doc := makeDocument(200)
	var want sum
	{
		var v any
		if err := json.Unmarshal(doc, &v); err != nil {
			panic(err)
		}
		want.any(v)
	}
	b.Logf("document: %d bytes, %d nodes", len(doc), want.nodes)
	verify := func(s sum) {
		if s != want {
			panic(fmt.Sprintf("checksum %+v, want %+v", s, want))
		}
	}
	grow := func(s []inode) []inode { return slices.Grow(s, max(64, cap(s))) }
	parseInto := func(nodes []inode, g func([]inode) []inode) []inode {
		d := idom{src: doc, nodes: nodes, grow: g}
		root := d.value()
		var s sum
		s.inode(d.nodes, root)
		verify(s)
		return d.nodes
	}
	nodesPool := sync.Pool{New: func() any { return new([]inode) }}
	arenaParse := func(a *arena.Arena, done func(*arena.Arena)) {
		parseInto(arena.MakeSlice[inode](a, 0, len(doc)/8), func(s []inode) []inode {
			return arena.Append(a, arena.MakeSlice[inode](a, 0, 2*cap(s)), s...)
		})
		done(a)
	}
	cases := []struct {
		name string
		req  func()
	}{
		{"encoding/json-any", func() {
			var v any
			if err := json.Unmarshal(doc, &v); err != nil {
				panic(err)
			}
			var s sum
			s.any(v)
			verify(s)
		}},
		{"go-pointer-dom", func() {
			d := pdom{src: doc}
			var s sum
			s.pnode(d.value())
			verify(s)
		}},
		{"go-index-dom", func() { parseInto(make([]inode, 0, len(doc)/8), grow) }},
		{"sync.Pool-index-dom", func() {
			p := nodesPool.Get().(*[]inode)
			*p = parseInto((*p)[:0], grow)
			nodesPool.Put(p)
		}},
		{"mutex-stack-index-dom", func() {
			nodeStack.put(parseInto(slices.Grow(nodeStack.get(), len(doc)/8), grow))
		}},
		{"arena-index-dom", func() { arenaParse(getArena(), putArena) }},
		{"arena-in-sync.Pool-index-dom", func() { arenaParse(getSyncArena(), putSyncArena) }},
	}
	withLive(b, func(b *testing.B) {
		for _, c := range cases {
			b.Run(c.name, func(b *testing.B) {
				b.SetBytes(int64(len(doc)))
				serve(b, func() func() { return c.req })
			})
		}
	})
}

type order struct {
	ID       int64       `json:"id"`
	Customer string      `json:"customer"`
	Currency string      `json:"currency"`
	Items    []orderItem `json:"items"`
}

type orderItem struct {
	SKU   string   `json:"sku"`
	Name  string   `json:"name"`
	Qty   int      `json:"qty"`
	Price float64  `json:"price"`
	Tags  []string `json:"tags"`
}

type quote struct {
	OrderID int64       `json:"order_id"`
	Lines   []quoteLine `json:"lines"`
	Total   float64     `json:"total"`
}

type quoteLine struct {
	SKU      string  `json:"sku"`
	Label    string  `json:"label"`
	Amount   float64 `json:"amount"`
	Discount float64 `json:"discount"`
}

func makeOrder(items int) []byte {
	o := order{ID: 42, Customer: "customer-42", Currency: "EUR"}
	for i := range items {
		o.Items = append(o.Items, orderItem{
			SKU: fmt.Sprintf("SKU-%06d", i), Name: fmt.Sprintf("Product number %d", i),
			Qty: 1 + i%5, Price: float64(100+i) / 4, Tags: []string{"red", "sale", fmt.Sprintf("batch-%d", i%9)},
		})
	}
	out, err := json.Marshal(o)
	if err != nil {
		panic(err)
	}
	return out
}

func buildQuote(o *order, lines []quoteLine, label func(name string, qty int) string) quote {
	q := quote{OrderID: o.ID}
	for _, it := range o.Items {
		amount := float64(it.Qty) * it.Price
		var disc float64
		if it.Qty >= 3 {
			disc = amount / 10
		}
		lines = append(lines, quoteLine{SKU: it.SKU, Label: label(it.Name, it.Qty), Amount: amount - disc, Discount: disc})
		q.Total += amount - disc
	}
	q.Lines = lines
	return q
}

func goLabel(name string, qty int) string { return name + " x" + strconv.Itoa(qty) }

func handleGo(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var o order
	if err := json.Unmarshal(body, &o); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	out, err := json.Marshal(buildQuote(&o, make([]quoteLine, 0, len(o.Items)), goLabel))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
}

type poolScratch struct {
	body  bytes.Buffer
	o     order
	lines []quoteLine
	out   bytes.Buffer
	enc   *json.Encoder
}

var poolScratches = sync.Pool{New: func() any {
	s := &poolScratch{}
	s.enc = json.NewEncoder(&s.out)
	return s
}}

func handlePool(w http.ResponseWriter, r *http.Request) {
	s := poolScratches.Get().(*poolScratch)
	defer poolScratches.Put(s)
	s.body.Reset()
	if _, err := s.body.ReadFrom(r.Body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.o.Items = s.o.Items[:0]
	if err := json.Unmarshal(s.body.Bytes(), &s.o); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := buildQuote(&s.o, s.lines[:0], goLabel)
	s.lines = q.Lines
	s.out.Reset()
	if err := s.enc.Encode(&q); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(s.out.Bytes())
}

type arenaWriter struct {
	a *arena.Arena
	b []byte
}

func (w *arenaWriter) Write(p []byte) (int, error) {
	w.b = arena.Append(w.a, w.b, p...)
	return len(p), nil
}

type arenaScratch struct {
	o     order
	lines []quoteLine
	out   arenaWriter
	enc   *json.Encoder
}

var arenaScratches = sync.Pool{New: func() any {
	s := &arenaScratch{}
	s.enc = json.NewEncoder(&s.out)
	return s
}}

func handleArena(w http.ResponseWriter, r *http.Request) {
	a := getArena()
	defer putArena(a)
	s := arenaScratches.Get().(*arenaScratch)
	defer arenaScratches.Put(s)
	n := r.ContentLength
	if n < 0 || n > 1<<20 {
		http.Error(w, "bad length", http.StatusBadRequest)
		return
	}
	body := arena.MakeSlice[byte](a, int(n), int(n))
	if _, err := io.ReadFull(r.Body, body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.o.Items = s.o.Items[:0]
	if err := json.Unmarshal(body, &s.o); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := buildQuote(&s.o, s.lines[:0], func(name string, qty int) string {
		b := arena.MakeSlice[byte](a, 0, len(name)+24)
		b = strconv.AppendInt(append(append(b, name...), " x"...), int64(qty), 10)
		return unsafe.String(unsafe.SliceData(b), len(b))
	})
	s.out.a, s.out.b = a, arena.MakeSlice[byte](a, 0, 16<<10)
	err := s.enc.Encode(&q)
	clear(s.lines[:cap(s.lines)])
	s.lines = q.Lines[:0]
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(s.out.b)
	s.out.a, s.out.b = nil, nil
}

var handlers = []struct {
	name string
	h    http.HandlerFunc
}{
	{"go", handleGo},
	{"sync.Pool", handlePool},
	{"sync.Pool+arena", handleArena},
}

type sinkWriter struct {
	h http.Header
	n int
}

func (w *sinkWriter) Header() http.Header         { return w.h }
func (w *sinkWriter) WriteHeader(int)             {}
func (w *sinkWriter) Write(p []byte) (int, error) { w.n += len(p); return len(p), nil }

func checkQuote(body []byte) {
	var q quote
	if err := json.Unmarshal(body, &q); err != nil || len(q.Lines) != 50 || q.Lines[49].Label != "Product number 49 x5" {
		panic(fmt.Sprintf("bad response: %v %.80s", err, body))
	}
}

func BenchmarkHTTPHandler(b *testing.B) {
	body := makeOrder(50)
	for _, hd := range handlers {
		rec := httptest.NewRecorder()
		hd.h(rec, httptest.NewRequest(http.MethodPost, "/quote", bytes.NewReader(body)))
		checkQuote(rec.Body.Bytes())
	}
	withLive(b, func(b *testing.B) {
		for _, hd := range handlers {
			b.Run(hd.name, func(b *testing.B) {
				serve(b, func() func() {
					rd := bytes.NewReader(body)
					r := httptest.NewRequest(http.MethodPost, "/quote", rd)
					w := &sinkWriter{h: http.Header{}}
					return func() {
						rd.Reset(body)
						hd.h(w, r)
					}
				})
			})
		}
	})
}

func BenchmarkHTTPServer(b *testing.B) {
	body := makeOrder(50)
	withLive(b, func(b *testing.B) {
		for _, hd := range handlers {
			b.Run(hd.name, func(b *testing.B) {
				srv := httptest.NewServer(hd.h)
				defer srv.Close()
				tr := &http.Transport{MaxIdleConnsPerHost: 256, DisableCompression: true}
				defer tr.CloseIdleConnections()
				c := &http.Client{Transport: tr}
				post := func(buf *bytes.Buffer) {
					resp, err := c.Post(srv.URL+"/quote", "application/json", bytes.NewReader(body))
					if err != nil {
						panic(err)
					}
					buf.Reset()
					_, err = buf.ReadFrom(resp.Body)
					if cerr := resp.Body.Close(); err == nil {
						err = cerr
					}
					if err != nil || resp.StatusCode != http.StatusOK {
						panic(fmt.Sprintf("status %d: %v", resp.StatusCode, err))
					}
				}
				var first bytes.Buffer
				post(&first)
				checkQuote(first.Bytes())
				serve(b, func() func() {
					var buf bytes.Buffer
					return func() { post(&buf) }
				})
			})
		}
	})
}
