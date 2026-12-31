package media

import (
	"bufio"
	"context"
	"errors"
	"io"

	"clara/internal/selected/channels/cloud/tools"
	"clara/pkg/tool/asr"
	"clara/pkg/tool/audiocpp"
	"clara/pkg/util/httputil"
)

// Dictate forwards raw mono PCM16 in consecutive, separately charged requests.
func (s *Service) Dictate(ctx context.Context, account string, pcm io.Reader, emit func(asr.Update) error) error {
	if s == nil {
		return toolchannel.ErrUnavailable
	}
	ch, err := s.ToolChannels.Resolve(ctx, account, toolchannel.ASR)
	if err != nil {
		return err
	}
	limits := ch.EffectiveLimits()
	client := audiocpp.Client{Endpoint: ch.Endpoint, Model: ch.Model, HTTP: httputil.Client(limits.ASRTimeout)}
	if ch.Provider != "audiocpp" || client.Lookup(ctx, "asr").Mode != "streaming" {
		return asr.ErrOffline
	}
	batch := asr.PCMBytes(limits.ASRBytes, limits.ASRSeconds, asr.LiveRate)
	if batch == 0 {
		return asr.ErrTooLarge
	}
	if err := emit(asr.Update{Type: "ready"}); err != nil {
		return err
	}
	src := bufio.NewReader(pcm)
	completed := false
	for {
		if _, err := src.Peek(2); err != nil {
			if err == io.EOF && src.Buffered() == 0 && completed {
				return emit(asr.Update{Type: "finish"})
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return asr.ErrInvalid
		}
		charge, err := s.ToolChannels.Start(ctx, account, ch, toolchannel.ASR)
		if err != nil {
			return err
		}
		result, err := asr.Live(ctx, client, src, int64(batch), emit)
		if completed && errors.Is(err, asr.ErrOffline) {
			err = asr.ErrUnavailable
		}
		if err = errors.Join(err, charge.Finish(ctx, (result.DurationMS+999)/1000, err)); err != nil {
			return err
		}
		if err := emit(asr.Update{Type: "done", Text: result.Text}); err != nil {
			return err
		}
		completed = true
	}
}
