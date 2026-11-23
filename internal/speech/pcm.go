package speech

import (
	"fmt"
	"math"
)

type pcmEmitter func(sampleRate int, pcm []byte) error

func bytesOnly(emit func([]byte) error) pcmEmitter {
	if emit == nil {
		return nil
	}
	return func(_ int, pcm []byte) error { return emit(pcm) }
}

type alignedPCM struct {
	emit    pcmEmitter
	pending byte
	partial bool
}

func (p *alignedPCM) write(sampleRate int, pcm []byte) error {
	if sampleRate < 1 || sampleRate > math.MaxInt32 {
		return fmt.Errorf("%w: invalid sample rate %d", ErrUnavailable, sampleRate)
	}
	if p.partial {
		if err := p.emit(sampleRate, []byte{p.pending, pcm[0]}); err != nil {
			return err
		}
		p.partial = false
		pcm = pcm[1:]
	}
	if len(pcm)%2 != 0 {
		p.pending = pcm[len(pcm)-1]
		p.partial = true
		pcm = pcm[:len(pcm)-1]
	}
	for len(pcm) > 0 {
		size := min(len(pcm), pcmChunk)
		if err := p.emit(sampleRate, pcm[:size]); err != nil {
			return err
		}
		pcm = pcm[size:]
	}
	return nil
}

func (p *alignedPCM) finish(audioBytes int64) error {
	if audioBytes == 0 {
		return fmt.Errorf("%w: empty PCM stream", ErrUnavailable)
	}
	if p.partial {
		return fmt.Errorf("%w: incomplete PCM sample", ErrUnavailable)
	}
	return nil
}
