package assistant

import "math"

// stretcher speeds speech up without raising its pitch (WSOLA).
type stretcher struct {
	speed float64
	win   []float64

	in   []float64
	base int
	ana  float64
	prev int
	tail []float64
}

const (
	stretchHop = 120
	stretchLen = 2 * stretchHop
	stretchTol = 60
)

func newStretcher(speed float64) *stretcher {
	s := &stretcher{speed: speed, prev: -1}
	s.win = make([]float64, stretchLen)
	for i := range s.win {
		s.win[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/stretchLen)
	}
	s.tail = make([]float64, stretchHop)
	return s
}

func (s *stretcher) active() bool { return s.speed > 1.001 || s.speed < 0.999 }

func (s *stretcher) process(pcm []byte) []byte {
	if !s.active() {
		return pcm
	}
	for i := 0; i+1 < len(pcm); i += 2 {
		s.in = append(s.in, float64(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8)))
	}
	var out []float64
	for {
		target := int(math.Round(s.ana))
		need := target + stretchTol + stretchLen
		if s.prev >= 0 {
			need = max(need, s.prev+stretchHop+stretchLen)
		}
		if need > s.base+len(s.in) {
			break
		}
		start := target
		if s.prev >= 0 {
			start = s.bestMatch(target)
		}
		seg := s.in[start-s.base : start-s.base+stretchLen]
		for i := 0; i < stretchHop; i++ {
			out = append(out, s.tail[i]+seg[i]*s.win[i])
		}
		for i := 0; i < stretchHop; i++ {
			s.tail[i] = seg[stretchHop+i] * s.win[stretchHop+i]
		}
		s.prev = start
		s.ana += stretchHop * s.speed
		s.trim()
	}
	return toPCM(out)
}

func (s *stretcher) bestMatch(target int) int {
	natural := s.in[s.prev+stretchHop-s.base:]
	best, bestScore := target, math.Inf(-1)
	lo := max(target-stretchTol, s.base)
	for p := lo; p <= target+stretchTol; p++ {
		cand := s.in[p-s.base:]
		score := 0.0
		for i := 0; i < stretchHop; i += 2 {
			score += natural[i] * cand[i]
		}
		if score > bestScore {
			best, bestScore = p, score
		}
	}
	return best
}

func (s *stretcher) trim() {
	keep := min(int(s.ana)-stretchTol, s.prev+stretchHop)
	if drop := keep - s.base; drop > 4096 {
		s.in = append(s.in[:0], s.in[drop:]...)
		s.base += drop
	}
}

func (s *stretcher) flush() []byte {
	if !s.active() {
		return nil
	}
	out := s.in
	if s.prev >= 0 {
		out = s.in[s.prev+stretchHop-s.base:]
	}
	pcm := toPCM(out)
	s.reset()
	return pcm
}

func (s *stretcher) reset() {
	*s = *newStretcher(s.speed)
}

func toPCM(samples []float64) []byte {
	out := make([]byte, 0, 2*len(samples))
	for _, v := range samples {
		x := int16(max(-32768, min(32767, math.Round(v))))
		out = append(out, byte(x), byte(uint16(x)>>8))
	}
	return out
}
