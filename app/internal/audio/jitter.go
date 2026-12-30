package audio

import (
	"math"
	"sync"
	"time"

	"github.com/kazzmir/opus-go/opus"
)

// 內部一律是 48 kHz 單聲道 float32，以下長度單位都是「樣本」。
const (
	sampleRate   = 48000
	msSamples    = sampleRate / 1000
	minTarget    = 40 * msSamples
	maxTarget    = 200 * msSamples
	targetMargin = 25 * msSamples  // 觀察到的抖動之外再多留的餘裕
	targetDecay  = 4 * msSamples   // 網路變好之後，每秒縮回 4 ms
	hardSlack    = 100 * msSamples // 超過目標這麼多就直接剪掉，不慢慢追
	maxConceal   = 100 * msSamples // 沒有封包可播時最多補這麼久，之後重新緩衝
	fade         = 5 * msSamples
	maxGap       = 10  // 連續遺失超過這麼多封包就直接跳過去
	maxPackets   = 150 // 沒有人讀取時的記憶體上限（約 3 秒）
	maxStretch   = 0.005
)

// Decoder 是 Opus 解碼器需要的部分；packet 為 nil 代表 PLC。
type Decoder interface {
	DecodeF32(packet []byte, pcm []float32, frameSize int, fec bool) (int, error)
	Close() error
}

type Packet struct {
	Sequence  uint16
	Timestamp uint32
	Payload   []byte
	Arrival   time.Time
}

type Stats struct {
	TargetMS, BufferedMS int
	// Lost：確定遺失；FEC：其中用後一個封包的備援資料補回的；
	// Late：太晚到而丟棄；Underruns：緩衝見底而重新緩衝的次數；Trimmed：剪掉的樣本數。
	Lost, FEC, Late, Underruns, Trimmed uint64
	Ratio                               float64
}

type queued struct {
	payload []byte
	samples int
}

// Jitter 是自適應抖動緩衝。Push 由網路端呼叫，Read 由音效卡的節奏拉取，
// 兩邊時鐘的差距用 ±0.5% 以內的重取樣吸收，所以延遲不會越積越多。
type Jitter struct {
	mu      sync.Mutex
	dec     Decoder
	packets map[uint16]queued
	queuedN int // packets 裡的總樣本數

	have    bool   // next 有效
	fresh   bool   // 還沒解過任何封包，next 可以往前移
	next    uint16 // 下一個要解的序號
	since   time.Time
	playing bool

	pcm       []float32
	pos       float64
	lastFrame int
	conceal   int

	target  float64
	level   float64
	ratio   float64
	gain    float32
	muted   bool
	scratch []float32

	// 抖動估計：base 是「最準時的封包」的相對延遲。
	hasClock bool
	lastTS   uint32
	unwrap   int64
	epoch    time.Time
	lastSeen time.Time
	base     float64

	stats Stats
}

func New() (*Jitter, error) {
	d, err := opus.NewDecoder(sampleRate, 1)
	if err != nil {
		return nil, err
	}
	return NewWithDecoder(d), nil
}

func NewWithDecoder(d Decoder) *Jitter {
	return &Jitter{
		dec: d, packets: map[uint16]queued{}, target: minTarget, ratio: 1,
		lastFrame: 20 * msSamples, scratch: make([]float32, 120*msSamples),
	}
}

func (j *Jitter) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.dec == nil {
		return nil
	}
	err := j.dec.Close()
	j.dec = nil
	return err
}

func (j *Jitter) Mute(on bool) {
	j.mu.Lock()
	j.muted = on
	j.mu.Unlock()
}

func (j *Jitter) Stats() Stats {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.stats
}

// PacketSamples 從 Opus TOC 算出封包長度（48 kHz 樣本數），不合法回 0。
func PacketSamples(p []byte) int {
	if len(p) == 0 {
		return 0
	}
	cfg := int(p[0] >> 3)
	var frame int
	switch {
	case cfg < 12:
		frame = [4]int{480, 960, 1920, 2880}[cfg&3]
	case cfg < 16:
		frame = [2]int{480, 960}[cfg&1]
	default:
		frame = [4]int{120, 240, 480, 960}[cfg&3]
	}
	count := 1
	switch p[0] & 3 {
	case 1, 2:
		count = 2
	case 3:
		if len(p) < 2 {
			return 0
		}
		count = int(p[1] & 63)
	}
	if n := frame * count; n <= 5760 {
		return n
	}
	return 0
}

func (j *Jitter) Push(p Packet) {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := PacketSamples(p.Payload)
	if j.dec == nil || n == 0 {
		return
	}
	j.observe(p)

	if j.have {
		if d := int(int16(p.Sequence - j.next)); d > 500 || d < -500 {
			j.clearPackets() // 對方重新起算序號
			j.have = false
		}
	}
	if !j.have {
		j.have, j.fresh, j.next, j.since = true, true, p.Sequence, p.Arrival
	}
	if d := int(int16(p.Sequence - j.next)); d < 0 {
		if !j.fresh || d < -32 {
			j.stats.Late++
			return
		}
		j.next = p.Sequence
	}
	if _, dup := j.packets[p.Sequence]; dup {
		return
	}
	j.packets[p.Sequence] = queued{append([]byte(nil), p.Payload...), n}
	j.queuedN += n
	for len(j.packets) > maxPackets {
		j.next = j.earliest()
		j.drop(j.next)
		j.next++
	}
}

// observe 依封包到達時間與 RTP 時戳的落差調整目標緩衝：變差立刻放大，變好慢慢縮。
func (j *Jitter) observe(p Packet) {
	if !j.hasClock {
		j.hasClock, j.lastTS, j.epoch, j.lastSeen = true, p.Timestamp, p.Arrival, p.Arrival
		j.unwrap, j.base = 0, 0
		return
	}
	j.unwrap += int64(int32(p.Timestamp - j.lastTS))
	j.lastTS = p.Timestamp
	elapsed := math.Max(0, p.Arrival.Sub(j.lastSeen).Seconds())
	j.lastSeen = p.Arrival
	rel := p.Arrival.Sub(j.epoch).Seconds()*sampleRate - float64(j.unwrap)
	j.base = math.Min(j.base+elapsed*msSamples, rel) // 每秒上浮 1 ms，跟得上時鐘漂移
	excess := rel - j.base
	if excess > 2*sampleRate { // 時戳跳號或長時間中斷，不是抖動
		j.base = rel
		excess = 0
	}
	want := math.Max(minTarget, math.Min(maxTarget, excess+targetMargin))
	if want >= j.target {
		j.target = want
	} else {
		j.target = math.Max(want, j.target-elapsed*targetDecay)
	}
}

func (j *Jitter) earliest() uint16 {
	best, bestD := j.next, math.MaxInt
	for s := range j.packets {
		if d := int(int16(s - j.next)); d < bestD {
			best, bestD = s, d
		}
	}
	return best
}

func (j *Jitter) drop(seq uint16) {
	j.queuedN -= j.packets[seq].samples
	delete(j.packets, seq)
}

func (j *Jitter) clearPackets() {
	clear(j.packets)
	j.queuedN = 0
}

func (j *Jitter) buffered() float64 {
	return math.Max(0, float64(len(j.pcm))-j.pos) + float64(j.queuedN)
}

// decodeNext 解出下一段並接到 pcm 後面；回傳 false 代表緩衝見底，要停下來重新緩衝。
func (j *Jitter) decodeNext() bool {
	var n int
	var err error
	real := false
	if p, ok := j.packets[j.next]; ok {
		n, err = j.dec.DecodeF32(p.payload, j.scratch, len(j.scratch), false)
		j.drop(j.next)
		if err == nil && n > 0 {
			j.lastFrame, real = n, true
		} else {
			n, err = j.dec.DecodeF32(nil, j.scratch, j.lastFrame, false)
		}
		j.next++
		j.conceal = 0
	} else if len(j.packets) > 0 {
		gap := int(int16(j.earliest() - j.next))
		if gap == 1 {
			n, err = j.dec.DecodeF32(j.packets[j.next+1].payload, j.scratch, j.lastFrame, true)
			j.stats.FEC++
		} else {
			n, err = j.dec.DecodeF32(nil, j.scratch, j.lastFrame, false)
		}
		if gap > maxGap {
			j.stats.Lost += uint64(gap)
			j.next = j.earliest()
		} else {
			j.stats.Lost++
			j.next++
		}
		j.conceal = 0
	} else {
		// 後面還沒有封包：可能只是晚到，補音但不前進序號，它來了仍然能播。
		if j.conceal >= maxConceal {
			return false
		}
		n, err = j.dec.DecodeF32(nil, j.scratch, j.lastFrame, false)
		j.conceal += j.lastFrame
		if err == nil && j.conceal >= maxConceal {
			for i := range n {
				j.scratch[i] *= 1 - float32(i+1)/float32(n)
			}
		}
	}
	if err != nil || n <= 0 {
		n = j.lastFrame
		clear(j.scratch[:n])
	}
	j.fresh = false
	start := len(j.pcm)
	j.pcm = append(j.pcm, j.scratch[:n]...)
	// 延遲偏高時，挑沒人說話的空檔整段拿掉，比變速更快也更聽不出來。
	if real && j.level-j.target > 20*msSamples && n > 2*fade && rms(j.scratch[:n]) < 0.003 {
		j.cut(start, n-fade)
		j.level -= float64(n - fade)
	}
	return true
}

// cut 從 at 開始拿掉 n 個樣本，接縫用交叉淡化。需要 at+n+fade <= len(pcm)。
func (j *Jitter) cut(at, n int) {
	for i := range fade {
		a := float32(i+1) / fade
		j.pcm[at+i] = j.pcm[at+i]*(1-a) + j.pcm[at+n+i]*a
	}
	j.pcm = append(j.pcm[:at+fade], j.pcm[at+n+fade:]...)
	j.stats.Trimmed += uint64(n)
}

// Read 一定填滿 dst，沒有聲音就填靜音。outRate 是音效卡的取樣率。
func (j *Jitter) Read(dst []float32, outRate int, now time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	clear(dst)
	if j.dec == nil || !j.have {
		return
	}
	if !j.playing {
		if len(j.packets) == 0 || now.Sub(j.since).Seconds()*sampleRate < j.target {
			return
		}
		j.playing, j.conceal, j.gain, j.ratio = true, 0, 0, 1
		j.pcm = append(j.pcm[:0], 0) // 第一個樣本只當內插的前一點
		j.pos = 1
		j.level = j.buffered()
	}

	if j.buffered() > j.target+hardSlack {
		for len(j.packets) > 0 && j.decodeNext() {
		}
		at := int(j.pos)
		if n := len(j.pcm) - at - int(j.target); n > fade && at+n+fade <= len(j.pcm) {
			j.cut(at, n)
		}
		j.level = j.buffered()
	}

	dt := float64(len(dst)) / float64(outRate)
	j.level += (j.buffered() - j.level) * math.Min(1, dt)
	errMS := (j.level - j.target) / msSamples
	want := 1 + math.Max(-maxStretch, math.Min(maxStretch, errMS*0.0002))
	j.ratio += (want - j.ratio) * math.Min(1, dt*5)
	step := j.ratio * sampleRate / float64(outRate)

	for i := range dst {
		for int(j.pos)+2 >= len(j.pcm) {
			if !j.decodeNext() {
				j.rebuffer()
				j.publish()
				return
			}
		}
		k := int(j.pos)
		v := hermite(j.pcm[k-1], j.pcm[k], j.pcm[k+1], j.pcm[k+2], float32(j.pos-float64(k)))
		if j.muted {
			j.gain = max(0, j.gain-1.0/fade)
		} else {
			j.gain = min(1, j.gain+1.0/fade)
		}
		dst[i] = max(-1, min(1, v*j.gain))
		j.pos += step
	}
	if used := int(j.pos) - 1; used > 0 {
		j.pcm = append(j.pcm[:0], j.pcm[used:]...)
		j.pos -= float64(used)
	}
	j.publish()
}

// rebuffer 停止播放並等下一個封包。序號保留，之後接著播或跳號都能處理。
func (j *Jitter) rebuffer() {
	j.playing, j.have = false, false
	j.pcm = j.pcm[:0]
	j.pos = 0
	j.stats.Underruns++
}

func (j *Jitter) publish() {
	j.stats.TargetMS = int(j.target / msSamples)
	j.stats.BufferedMS = int(math.Max(0, j.level) / msSamples)
	j.stats.Ratio = j.ratio
}

func hermite(a, b, c, d, t float32) float32 {
	c1 := (c - a) / 2
	c2 := a - 2.5*b + 2*c - d/2
	c3 := (d-a)/2 + 1.5*(b-c)
	return ((c3*t+c2)*t+c1)*t + b
}

func rms(p []float32) float64 {
	if len(p) == 0 {
		return 0
	}
	var sum float64
	for _, v := range p {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(p)))
}

// Level 把 RMS 換成 0..1 的音量條數值（-55 dB 到 -10 dB）。
func Level(rms float64) float64 {
	db := 20 * math.Log10(rms+1e-9)
	return math.Max(0, math.Min(1, (db+55)/45))
}
