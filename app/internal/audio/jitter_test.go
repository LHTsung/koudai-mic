package audio

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"

	libc "github.com/kazzmir/opus-go/libcshim"
	"github.com/kazzmir/opus-go/opus"
	"github.com/kazzmir/opus-go/opusccenc"
)

const frame = 960

// encodeFEC 用 libopus 編碼並開啟 inband FEC，和瀏覽器在掉包時的設定相同。
func encodeFEC(t *testing.T, pcm []int16, bitrate int32) [][]byte {
	t.Helper()
	tls := libc.NewTLS()
	defer tls.Close()
	st, err := opusccenc.Opus_opus_encoder_create(tls, 48000, 1, int32(opus.ApplicationVoIP))
	if err != nil {
		t.Fatal(err)
	}
	defer opusccenc.Opus_opus_encoder_destroy(tls, st)
	bp := tls.Alloc(16)
	defer tls.Free(16)
	const packetLossPerc = 4014
	for _, c := range [][2]int32{{opusccenc.OPUS_SET_BITRATE_REQUEST, bitrate}, {opusccenc.OPUS_SET_INBAND_FEC_REQUEST, 1}, {packetLossPerc, 20}} {
		if r := opusccenc.Opus_opus_encoder_ctl(tls, st, c[0], libc.VaList(bp, c[1])); r != 0 {
			t.Fatalf("ctl %d: %d", c[0], r)
		}
	}
	in := tls.Alloc(frame * 2)
	defer tls.Free(frame * 2)
	out := tls.Alloc(1504)
	defer tls.Free(1504)
	var packets [][]byte
	for i := 0; i+frame <= len(pcm); i += frame {
		copy(int16At(in, frame), pcm[i:i+frame])
		n := opusccenc.Opus_opus_encode(tls, st, in, frame, out, 1500)
		if n <= 0 {
			t.Fatalf("encode: %d", n)
		}
		packets = append(packets, append([]byte(nil), bytesAt(out, int(n))...))
	}
	return packets
}

func encodeTone(t *testing.T, seconds float64, hz float64) [][]byte {
	t.Helper()
	enc, err := opus.NewEncoder(48000, 1, opus.ApplicationVoIP)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	var packets [][]byte
	pcm := make([]int16, frame)
	buf := make([]byte, 1500)
	for i := range int(seconds * 50) {
		for k := range pcm {
			pcm[k] = int16(8000 * math.Sin(2*math.Pi*hz*float64(i*frame+k)/48000))
		}
		n, err := enc.Encode(pcm, frame, buf)
		if err != nil {
			t.Fatal(err)
		}
		packets = append(packets, append([]byte(nil), buf[:n]...))
	}
	return packets
}

type arrival struct {
	seq int
	at  float64 // 秒
}

type result struct {
	pcm     []float32
	stats   Stats
	history []Stats // 每 10 ms 一筆
}

// play 用模擬時鐘重播：封包依 arrivals 到達，音效卡每 10 ms 拿 480 個樣本，
// clock 是音效卡相對於手機的快慢（1.001 代表快 0.1%）。
func play(t *testing.T, j *Jitter, packets [][]byte, arrivals []arrival, seconds, clock float64) result {
	t.Helper()
	epoch := time.Unix(1000, 0)
	var r result
	next := 0
	buf := make([]float32, 480)
	for i := 0; ; i++ {
		now := float64(i) * 0.01 / clock
		if now > seconds {
			break
		}
		for next < len(arrivals) && arrivals[next].at <= now {
			a := arrivals[next]
			j.Push(Packet{Sequence: uint16(65500 + a.seq), Timestamp: uint32(4294960000 + a.seq*frame),
				Payload: packets[a.seq], Arrival: epoch.Add(time.Duration(a.at * 1e9))})
			next++
		}
		j.Read(buf, 48000, epoch.Add(time.Duration(now*1e9)))
		r.pcm = append(r.pcm, buf...)
		r.history = append(r.history, j.Stats())
	}
	r.stats = j.Stats()
	return r
}

func steady(n int, lost func(int) bool, delay func(int) float64) []arrival {
	var out []arrival
	for i := range n {
		if lost != nil && lost(i) {
			continue
		}
		at := float64(i) * 0.02
		if delay != nil {
			at += delay(i)
		}
		out = append(out, arrival{i, at})
	}
	for i := 1; i < len(out); i++ { // 依到達時間排序（插入排序，資料幾乎已排好）
		for k := i; k > 0 && out[k].at < out[k-1].at; k-- {
			out[k], out[k-1] = out[k-1], out[k]
		}
	}
	return out
}

func maxStep(p []float32) float64 {
	var m float64
	for i := 1; i < len(p); i++ {
		m = math.Max(m, math.Abs(float64(p[i]-p[i-1])))
	}
	return m
}

// silentRuns 回傳超過 ms 毫秒的靜音段數。
func silentRuns(p []float32, ms int) int {
	runs, n := 0, 0
	for _, v := range p {
		if math.Abs(float64(v)) < 1e-4 {
			if n++; n == ms*48 {
				runs++
			}
		} else {
			n = 0
		}
	}
	return runs
}

func newJitter(t *testing.T) *Jitter {
	t.Helper()
	j, err := New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return j
}

// 8000/32768 的 440 Hz 正弦波相鄰樣本最多差 0.0141；超過這個倍數就是爆音。
const clickLimit = 0.0141 * 1.8

func TestCleanStream(t *testing.T) {
	p := encodeTone(t, 40, 440)
	r := play(t, newJitter(t), p, steady(len(p), nil, nil), 39.9, 1)
	if r.stats.Lost+r.stats.Late+r.stats.Underruns+r.stats.Trimmed != 0 {
		t.Fatalf("乾淨的串流不該有損失：%+v", r.stats)
	}
	if r.stats.TargetMS != 40 || r.stats.BufferedMS < 25 || r.stats.BufferedMS > 60 {
		t.Fatalf("緩衝不在 40 ms 附近：%+v", r.stats)
	}
	if m := maxStep(r.pcm); m > clickLimit {
		t.Fatalf("有爆音：%.4f", m)
	}
	if silentRuns(r.pcm[9600:], 5) != 0 {
		t.Fatal("中間有斷音")
	}
	crossings, tail := 0, r.pcm[len(r.pcm)-8*48000:]
	for i := 1; i < len(tail); i++ {
		if tail[i-1] < 0 && tail[i] >= 0 {
			crossings++
		}
	}
	if crossings < 3518 || crossings > 3522 { // 8 秒的 440 Hz
		t.Fatalf("音高跑掉了：8 秒內 %d 個週期", crossings)
	}
}

func TestLossIsConcealed(t *testing.T) {
	p := encodeTone(t, 20, 440)
	rng := rand.New(rand.NewPCG(1, 2))
	dropped := 0
	r := play(t, newJitter(t), p, steady(len(p), func(i int) bool {
		if i > 10 && rng.Float64() < .05 {
			dropped++
			return true
		}
		return false
	}, nil), 19.8, 1)
	if r.stats.Lost < uint64(dropped)-1 || r.stats.Lost > uint64(dropped) {
		t.Fatalf("丟了 %d 個，記錄 %d", dropped, r.stats.Lost)
	}
	if r.stats.FEC == 0 || silentRuns(r.pcm[9600:], 20) != 0 || maxStep(r.pcm) > clickLimit*2 {
		t.Fatalf("補音不正常：%+v step=%.4f", r.stats, maxStep(r.pcm))
	}
}

func TestReorderAndDuplicate(t *testing.T) {
	p := encodeTone(t, 5, 440)
	a := steady(len(p), nil, func(i int) float64 {
		if i%7 == 3 {
			return .025 // 比下一個封包還晚到
		}
		return 0
	})
	for i := 50; i < len(a); i += 50 {
		a = append(a[:i], append([]arrival{a[i-1]}, a[i:]...)...)
	}
	r := play(t, newJitter(t), p, a, 4.9, 1)
	if r.stats.Lost != 0 || r.stats.Underruns != 0 || maxStep(r.pcm) > clickLimit {
		t.Fatalf("亂序與重複不該影響聲音：%+v step=%.4f", r.stats, maxStep(r.pcm))
	}
}

// 音效卡與手機時鐘各差 ±300 ppm，跑 10 分鐘，延遲必須維持不變。
func TestClockDriftDoesNotAccumulate(t *testing.T) {
	p := encodeTone(t, 1, 400) // 400 Hz 在 20 ms 內是整數週期，可以重複播
	for _, clock := range []float64{0.9997, 1.0003} {
		const minutes = 10
		n := minutes * 60 * 50
		packets := make([][]byte, n)
		for i := range packets {
			packets[i] = p[10+i%30]
		}
		r := play(t, newJitter(t), packets, steady(n, nil, nil), minutes*60-1, clock)
		if r.stats.Underruns != 0 || r.stats.Trimmed != 0 || r.stats.Late != 0 {
			t.Fatalf("clock %.4f：%+v", clock, r.stats)
		}
		for i, s := range r.history[500:] {
			if s.BufferedMS < 20 || s.BufferedMS > 65 {
				t.Fatalf("clock %.4f：第 %d 筆緩衝漂到 %d ms", clock, i, s.BufferedMS)
			}
		}
		var sum float64
		half := r.history[len(r.history)/2:]
		for _, s := range half {
			sum += s.Ratio
		}
		if mean := sum / float64(len(half)); math.Abs(mean-1/clock) > 5e-5 {
			t.Fatalf("clock %.4f：平均重取樣比例 %.5f", clock, mean)
		}
	}
}

func TestTargetGrowsThenShrinks(t *testing.T) {
	p := encodeTone(t, 90, 440)
	rng := rand.New(rand.NewPCG(3, 4))
	r := play(t, newJitter(t), p, steady(len(p), nil, func(i int) float64 {
		if i > 250 && i < 750 {
			return rng.Float64() * .12
		}
		return 0
	}), 89.5, 1)
	peak := 0
	for _, s := range r.history {
		peak = max(peak, s.TargetMS)
	}
	if peak < 100 || peak > 200 {
		t.Fatalf("網路變差時目標應放大到 100～200 ms，實際 %d", peak)
	}
	if r.stats.TargetMS != 40 || r.stats.BufferedMS > 60 {
		t.Fatalf("網路恢復後沒有縮回：%+v", r.stats)
	}
}

func TestOutageRecovers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lost  func(int) bool
		delay func(int) float64
	}{
		{"中斷三秒，封包全丟", func(i int) bool { return i >= 200 && i < 350 }, nil},
		{"卡住兩秒後一次湧入", nil, func(i int) float64 {
			if i >= 200 && i < 300 {
				return float64(300-i) * .02
			}
			return 0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := encodeTone(t, 20, 440)
			r := play(t, newJitter(t), p, steady(len(p), tc.lost, tc.delay), 19.5, 1)
			if silentRuns(r.pcm[8*48000:], 5) != 0 {
				t.Fatalf("恢復後仍有斷音：%+v", r.stats)
			}
			if r.stats.BufferedMS > r.stats.TargetMS+30 {
				t.Fatalf("恢復後延遲沒有收斂：%+v", r.stats)
			}
			if m := maxStep(r.pcm); m > clickLimit*2 {
				t.Fatalf("有爆音：%.4f", m)
			}
		})
	}
}

func TestMuteAndSampleRate(t *testing.T) {
	p := encodeTone(t, 2, 440)
	j := newJitter(t)
	r := play(t, j, p, steady(50, nil, nil), 0.9, 1)
	if rms(r.pcm[24000:43200]) < .1 {
		t.Fatal("應該要有聲音")
	}
	j.Mute(true)
	out := make([]float32, 480)
	j.Read(out, 48000, time.Unix(1001, 0))
	j.Read(out, 48000, time.Unix(1001, 0))
	if rms(out) != 0 {
		t.Fatal("靜音後仍有聲音")
	}

	j = newJitter(t)
	for i := range 40 {
		j.Push(Packet{Sequence: uint16(i), Timestamp: uint32(i * frame), Payload: p[i], Arrival: time.Unix(0, 0)})
	}
	out = make([]float32, 4410)
	j.Read(out, 44100, time.Unix(1, 0))
	crossings := 0
	for i := 1; i < len(out); i++ {
		if out[i-1] < 0 && out[i] >= 0 {
			crossings++
		}
	}
	if crossings < 42 || crossings > 46 { // 0.1 秒的 440 Hz
		t.Fatalf("44.1 kHz 輸出的音高不對：%d 個週期", crossings)
	}
}

// recorder 記下每個序號實際解出的聲音；noFEC 時把 FEC 換成 PLC 當對照組。
type recorder struct {
	Decoder
	noFEC bool
	out   []float32
}

func (r *recorder) DecodeF32(p []byte, pcm []float32, n int, fec bool) (int, error) {
	if fec && r.noFEC {
		p, fec = nil, false
	}
	got, err := r.Decoder.DecodeF32(p, pcm, n, fec)
	r.out = append(r.out, pcm[:max(0, got)]...)
	return got, err
}

func TestFECRecoversLostPackets(t *testing.T) {
	// 音高每 100 ms 跳一次，掉的剛好是每個新音高的第一個封包，單靠 PLC 猜不到。
	pcm := make([]int16, 6*48000)
	phase := 0.0
	for i := range pcm {
		f := 130 + 30*float64((i/4800*7)%6)
		phase += 2 * math.Pi * f / 48000
		pcm[i] = int16(5000*math.Sin(phase) + 2500*math.Sin(2*phase) + 1500*math.Sin(3*phase))
	}
	packets := encodeFEC(t, pcm, 32000)
	lost := func(i int) bool { return i > 5 && i%5 == 0 }
	run := func(drop, noFEC bool) (*recorder, Stats) {
		d, err := opus.NewDecoder(48000, 1)
		if err != nil {
			t.Fatal(err)
		}
		rec := &recorder{Decoder: d, noFEC: noFEC}
		j := NewWithDecoder(rec)
		defer j.Close()
		f := lost
		if !drop {
			f = nil
		}
		return rec, play(t, j, packets, steady(len(packets), f, nil), 5.8, 1).stats
	}
	ref, _ := run(false, false)
	fec, st := run(true, false)
	plc, _ := run(true, true)
	if st.FEC < 50 {
		t.Fatalf("FEC 次數太少：%+v", st)
	}
	errOf := func(r *recorder) float64 {
		var sum float64
		n := min(len(r.out), len(ref.out)) / frame
		for i := range n {
			if lost(i) {
				for k := i * frame; k < (i+1)*frame; k++ {
					sum += math.Pow(float64(r.out[k]-ref.out[k]), 2)
				}
			}
		}
		return math.Sqrt(sum)
	}
	t.Logf("st=%+v len=%d/%d/%d fec=%.2f plc=%.2f", st, len(ref.out), len(fec.out), len(plc.out), errOf(fec), errOf(plc))
	if a, b := errOf(fec), errOf(plc); a > b*.6 {
		t.Fatalf("FEC 沒有比 PLC 好：%.2f 對 %.2f", a, b)
	}
}

func TestPacketSamples(t *testing.T) {
	for _, c := range []struct {
		p    []byte
		want int
	}{{nil, 0}, {[]byte{1 << 3}, 960}, {[]byte{3 << 3}, 2880}, {[]byte{31<<3 | 1}, 1920}, {[]byte{31<<3 | 3, 3}, 2880}, {[]byte{3<<3 | 3, 63}, 0}, {[]byte{3}, 0}} {
		if got := PacketSamples(c.p); got != c.want {
			t.Errorf("%v：%d，應為 %d", c.p, got, c.want)
		}
	}
}

func TestGarbagePayloadDoesNotPanic(t *testing.T) {
	j := newJitter(t)
	rng := rand.New(rand.NewPCG(5, 6))
	out := make([]float32, 480)
	for i := range 3000 {
		b := make([]byte, rng.IntN(200))
		for k := range b {
			b[k] = byte(rng.Uint32())
		}
		now := time.Unix(0, int64(i)*2e7)
		j.Push(Packet{Sequence: uint16(rng.Uint32()), Timestamp: rng.Uint32(), Payload: b, Arrival: now})
		j.Read(out, 48000, now)
		for _, v := range out {
			if v != v || v > 1 || v < -1 {
				t.Fatal("輸出超出範圍")
			}
		}
	}
}

func TestLevel(t *testing.T) {
	if Level(0) != 0 || Level(1) != 1 {
		t.Fatal("端點不對")
	}
	if v := Level(math.Pow(10, -32.5/20)); math.Abs(v-.5) > 1e-6 {
		t.Fatalf("-32.5 dB 應為 0.5，實際 %f", v)
	}
}

func BenchmarkRead(b *testing.B) {
	j, _ := New()
	defer j.Close()
	enc, _ := opus.NewEncoder(48000, 1, opus.ApplicationVoIP)
	pcm := make([]int16, frame)
	for i := range pcm {
		pcm[i] = int16(8000 * math.Sin(float64(i)/20))
	}
	buf := make([]byte, 1500)
	n, _ := enc.Encode(pcm, frame, buf)
	out := make([]float32, frame)
	for i := range b.N {
		now := time.Unix(0, int64(i)*2e7)
		j.Push(Packet{Sequence: uint16(i), Timestamp: uint32(i * frame), Payload: buf[:n], Arrival: now})
		j.Read(out, 48000, now)
	}
}
