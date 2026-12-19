package shazam

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
)

const (
	SampleRate     = 16000
	SegmentSeconds = 12

	frameLen     = 2048
	hopLen       = 128
	binCount     = frameLen/2 + 1
	historyLen   = 256
	peakLag      = 45
	refLag       = 48
	firstPeakBin = 10
	lastPeakBin  = 1014
	minPeakPower = 1.0 / 64.0
	fftScale     = 131072.0
)

var (
	freqNeighbourDists = [4]int{2, 3, 6, 9}
	timeNeighbourDists = [7]int{4, 7, 14, 21, 28, 35, 42}
	spreadBackLags     = [3]int{1, 3, 6}

	hannWindow = func() [frameLen]float64 {
		var w [frameLen]float64
		period := float64(frameLen + 1)
		for i := range frameLen {
			s := math.Sin(math.Pi * float64(i+1) / period)
			w[i] = s * s
		}
		return w
	}()

	bitRev2048 = func() [frameLen]uint16 {
		var rev [frameLen]uint16
		const bits = 11
		for i := range frameLen {
			x := uint16(i)
			var r uint16
			for b := 0; b < bits; b++ {
				r = (r << 1) | (x & 1)
				x >>= 1
			}
			rev[i] = r
		}
		return rev
	}()

	fftTwiddles = func() [frameLen / 2]complex128 {
		var tw [frameLen / 2]complex128
		for k := range frameLen / 2 {
			angle := -2.0 * math.Pi * float64(k) / float64(frameLen)
			sin, cos := math.Sincos(angle)
			tw[k] = complex(cos, sin)
		}
		return tw
	}()
)

// Signature holds an encoded Shazam audio fingerprint ready for discovery/v5.
type Signature struct {
	URI        string
	SampleMS   int
	NumSamples int
	PeakCount  int
}

type frame struct {
	power  [binCount]float64
	spread [binCount]float64
}

type history struct {
	frames [historyLen]frame
	count  int
}

func (h *history) slot(lag int) int {
	return (h.count + historyLen - 1 - lag) % historyLen
}

func (h *history) ago(lag int) *frame {
	return &h.frames[h.slot(lag)]
}

type peak struct {
	frame     uint32
	magnitude uint16
	bin       uint16
}

// DecodePCM16LE converts mono little-endian signed 16-bit PCM bytes into samples.
func DecodePCM16LE(pcm []byte) []int16 {
	n := len(pcm) / 2
	if n == 0 {
		return nil
	}
	out := make([]int16, n)
	for i := range n {
		out[i] = int16(binary.LittleEndian.Uint16(pcm[i*2:]))
	}
	return out
}

// MiddleSegment returns the centered maxSeconds clip if samples is longer than
// maxSeconds*SampleRate, or samples unchanged otherwise.
func MiddleSegment(samples []int16, maxSeconds int) []int16 {
	if maxSeconds <= 0 {
		maxSeconds = SegmentSeconds
	}
	segLen := maxSeconds * SampleRate
	if len(samples) <= segLen {
		return samples
	}
	mid := len(samples) / 2
	half := segLen / 2
	return samples[mid-half : mid+half]
}

// FingerprintPCM16LE builds a Shazam signature from raw 16 kHz mono s16le PCM bytes.
func FingerprintPCM16LE(pcm []byte) (Signature, error) {
	if len(pcm) < hopLen*2*refLag {
		return Signature{}, fmt.Errorf("audio clip too short for recognition (%d bytes)", len(pcm))
	}
	samples := DecodePCM16LE(pcm)
	return FingerprintSamples(MiddleSegment(samples, SegmentSeconds))
}

// FingerprintSamples generates a Shazam signature for a slice of 16 kHz mono samples,
// capping at SegmentSeconds*SampleRate samples.
func FingerprintSamples(samples []int16) (Signature, error) {
	maxSamples := SegmentSeconds * SampleRate
	if len(samples) > maxSamples {
		samples = samples[:maxSamples]
	}
	// Align to whole hops; ensure at least enough hops to pass peakLag.
	hops := len(samples) / hopLen
	if hops <= peakLag {
		return Signature{}, fmt.Errorf("audio clip too short for recognition (%d samples)", len(samples))
	}
	numSamples := hops * hopLen

	var ring [frameLen]int16
	var hist history
	var bands [4][]peak
	var fftBuf [frameLen]complex128
	var timeNeigh [len(timeNeighbourDists) * 2]*frame

	for h := range hops {
		hop := samples[h*hopLen : (h+1)*hopLen]
		copy(ring[:frameLen-hopLen], ring[hopLen:])
		copy(ring[frameLen-hopLen:], hop)

		for i := range frameLen {
			fftBuf[bitRev2048[i]] = complex(float64(ring[i])*hannWindow[i], 0)
		}
		fft2048InPlace(&fftBuf)

		var power [binCount]float64
		for k := range binCount {
			re := real(fftBuf[k])
			im := imag(fftBuf[k])
			p := (re*re + im*im) / fftScale
			if p < 1e-10 {
				p = 1e-10
			}
			power[k] = p
		}

		spread := power
		for b := 0; b <= binCount-3; b++ {
			m := power[b]
			if power[b+1] > m {
				m = power[b+1]
			}
			if power[b+2] > m {
				m = power[b+2]
			}
			spread[b] = m
		}

		hist.count++
		for _, lag := range spreadBackLags {
			earlier := &hist.ago(lag).spread
			for b := range binCount {
				if spread[b] > earlier[b] {
					earlier[b] = spread[b]
				}
			}
		}

		cur := hist.ago(0)
		cur.power = power
		cur.spread = spread

		if hist.count > peakLag {
			pickPeaks(&hist, &bands, &timeNeigh)
		}
	}

	return encodeSignature(numSamples, &bands)
}

func pickPeaks(hist *history, bands *[4][]peak, timeNeigh *[len(timeNeighbourDists) * 2]*frame) {
	frameIndex := uint32(hist.count - 1 - peakLag)
	candidate := &hist.ago(peakLag).power
	reference := &hist.ago(refLag).spread

	for i, d := range timeNeighbourDists {
		timeNeigh[i*2] = hist.ago(refLag - d)
		timeNeigh[i*2+1] = hist.ago(refLag + d)
	}

	for bin := firstPeakBin; bin <= lastPeakBin; bin++ {
		p := candidate[bin]
		below := bin - 1
		if p < minPeakPower || p < reference[below] {
			continue
		}

		beatsFreq := true
		for _, d := range freqNeighbourDists {
			if p <= reference[below-d] || p <= reference[below+d] {
				beatsFreq = false
				break
			}
		}
		if !beatsFreq {
			continue
		}

		beatsTime := true
		for _, tf := range timeNeigh {
			if p <= tf.spread[below] {
				beatsTime = false
				break
			}
		}
		if !beatsTime {
			continue
		}

		mag := logMagnitude(p)
		magBefore := logMagnitude(candidate[bin-1])
		magAfter := logMagnitude(candidate[bin+1])
		curvature := mag*2.0 - magBefore - magAfter
		if curvature == 0 {
			continue
		}
		offset := (magAfter - magBefore) * 32.0 / curvature
		refined := int(float64(bin)*64.0 + offset)
		if refined < 0 || refined > math.MaxUint16 {
			continue
		}

		freqHz := float64(refined) * (float64(SampleRate) / 2.0 / float64(frameLen/2) / 64.0)
		var band int
		switch {
		case freqHz < 250 || freqHz > 5500:
			continue
		case freqHz < 520:
			band = 0
		case freqHz < 1450:
			band = 1
		case freqHz < 3500:
			band = 2
		default:
			band = 3
		}

		magInt := int(mag)
		if magInt < 0 {
			magInt = 0
		} else if magInt > math.MaxUint16 {
			magInt = math.MaxUint16
		}
		bands[band] = append(bands[band], peak{
			frame:     frameIndex,
			magnitude: uint16(magInt),
			bin:       uint16(refined),
		})
	}
}

func logMagnitude(power float64) float64 {
	return math.Max(minPeakPower, math.Log(power))*1477.3 + 6144.0
}

func fft2048InPlace(buf *[frameLen]complex128) {
	for size := 2; size <= frameLen; size <<= 1 {
		half := size >> 1
		step := frameLen / size
		for start := 0; start < frameLen; start += size {
			for k := range half {
				tw := fftTwiddles[k*step]
				evenIdx := start + k
				oddIdx := evenIdx + half
				t := tw * buf[oddIdx]
				u := buf[evenIdx]
				buf[evenIdx] = u + t
				buf[oddIdx] = u - t
			}
		}
	}
}

func encodeSignature(numSamples int, bands *[4][]peak) (Signature, error) {
	var contents bytes.Buffer
	totalPeaks := 0
	var le2 [2]byte
	var le4 [4]byte

	for band := range 4 {
		peaks := bands[band]
		if len(peaks) == 0 {
			continue
		}
		totalPeaks += len(peaks)
		var peakBuf bytes.Buffer
		var lastFrame uint32

		for _, p := range peaks {
			if p.frame-lastFrame >= 255 {
				peakBuf.WriteByte(0xff)
				binary.LittleEndian.PutUint32(le4[:], p.frame)
				peakBuf.Write(le4[:])
				lastFrame = p.frame
			}
			peakBuf.WriteByte(byte(p.frame - lastFrame))
			binary.LittleEndian.PutUint16(le2[:], p.magnitude)
			peakBuf.Write(le2[:])
			binary.LittleEndian.PutUint16(le2[:], p.bin)
			peakBuf.Write(le2[:])
			lastFrame = p.frame
		}

		rawPeaks := peakBuf.Bytes()
		binary.LittleEndian.PutUint32(le4[:], 0x60030040+uint32(band))
		contents.Write(le4[:])
		binary.LittleEndian.PutUint32(le4[:], uint32(len(rawPeaks)))
		contents.Write(le4[:])
		contents.Write(rawPeaks)
		if rem := len(rawPeaks) % 4; rem != 0 {
			for range 4 - rem {
				contents.WriteByte(0)
			}
		}
	}

	if totalPeaks == 0 {
		return Signature{}, fmt.Errorf("no audio peaks found (clip may be silent)")
	}

	contentBytes := contents.Bytes()
	sizeMinusHeader := uint32(len(contentBytes) + 8)
	raw := make([]byte, 48+8+len(contentBytes))

	binary.LittleEndian.PutUint32(raw[0:4], 0xcafe2580)
	// raw[4:8] = crc32 computed below
	binary.LittleEndian.PutUint32(raw[8:12], sizeMinusHeader)
	binary.LittleEndian.PutUint32(raw[12:16], 0x94119c00)
	// raw[16:28] = void1 (zero)
	binary.LittleEndian.PutUint32(raw[28:32], uint32(3<<27))
	// raw[32:40] = void2 (zero)
	binary.LittleEndian.PutUint32(raw[40:44], uint32(float64(numSamples)+float64(SampleRate)*0.24))
	binary.LittleEndian.PutUint32(raw[44:48], uint32((15<<19)+0x40000))
	binary.LittleEndian.PutUint32(raw[48:52], 0x40000000)
	binary.LittleEndian.PutUint32(raw[52:56], sizeMinusHeader)
	copy(raw[56:], contentBytes)

	sum := crc32.ChecksumIEEE(raw[8:])
	binary.LittleEndian.PutUint32(raw[4:8], sum)

	return Signature{
		URI:        "data:audio/vnd.shazam.sig;base64," + base64.StdEncoding.EncodeToString(raw),
		SampleMS:   numSamples * 1000 / SampleRate,
		NumSamples: numSamples,
		PeakCount:  totalPeaks,
	}, nil
}
