package telegram

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"clara/internal/selected/channels/cloud/wire"
	"github.com/Eyevinn/mp4ff/aac"
	"github.com/Eyevinn/mp4ff/bits"
	"github.com/Eyevinn/mp4ff/mp4"
	"github.com/tcolgate/mp3"
)

func prepareAudio(ctx context.Context, file wire.File) (wire.File, error) {
	if len(file.Body) >= 8 && string(file.Body[4:8]) == "ftyp" {
		media, err := mp4Media(ctx, file.Body, false)
		if err != nil {
			return wire.File{}, err
		}
		file.Name, file.Mime = mediaFilename(file.Name, ".m4a"), "audio/mp4"
		file.Media = media
		return file, nil
	}
	duration, err := mp3Duration(ctx, file.Body)
	if err != nil {
		return wire.File{}, err
	}
	file.Name, file.Mime = mediaFilename(file.Name, ".mp3"), "audio/mpeg"
	file.Media = &wire.FileMedia{Duration: duration}
	return file, nil
}

func prepareVideo(ctx context.Context, file wire.File) (wire.File, error) {
	media, err := mp4Media(ctx, file.Body, true)
	if err != nil {
		return wire.File{}, err
	}
	file.Name, file.Mime = mediaFilename(file.Name, ".mp4"), "video/mp4"
	file.Media = media
	return file, nil
}

func mp4Media(ctx context.Context, data []byte, video bool) (*wire.FileMedia, error) {
	asset, err := mp4.DecodeFileSR(bits.NewFixedSliceReader(data))
	if err != nil || asset.Ftyp == nil || asset.Moov == nil || asset.Moov.Mvhd == nil {
		return nil, fmt.Errorf("invalid Telegram MP4 container")
	}
	var audioTrack, videoTrack *mp4.TrakBox
	var width, height int
	for _, track := range asset.Moov.Traks {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if track.Tkhd == nil || track.Mdia == nil || track.Mdia.Hdlr == nil || track.Mdia.Mdhd == nil {
			return nil, fmt.Errorf("invalid Telegram MP4 track header")
		}
		kind := track.Mdia.Hdlr.HandlerType
		if kind != "soun" && kind != "vide" {
			continue
		}
		if track.Mdia.Minf == nil || track.Mdia.Minf.Stbl == nil || track.Mdia.Minf.Stbl.Stsd == nil {
			return nil, fmt.Errorf("invalid Telegram MP4 sample table")
		}
		description := track.Mdia.Minf.Stbl.Stsd
		if kind == "soun" {
			if !isAAC(description) {
				return nil, fmt.Errorf("Telegram MP4 audio tracks must use AAC")
			}
			if audioTrack == nil {
				audioTrack = track
			}
			continue
		}
		entry := description.AvcX
		if !video || entry == nil || entry.AvcC == nil || len(description.Children) != 1 {
			return nil, fmt.Errorf("Telegram video requires an H.264 MP4, and M4A must contain only audio")
		}
		if videoTrack == nil {
			videoTrack = track
			width, height = int(entry.Width), int(entry.Height)
			matrix := track.Tkhd.Matrix
			if matrix[0] == 0 && matrix[4] == 0 && matrix[1] != 0 && matrix[3] != 0 {
				width, height = height, width
			}
		}
	}
	track := audioTrack
	if video {
		track = videoTrack
		if width == 0 || height == 0 {
			return nil, fmt.Errorf("Telegram video has no H.264 picture")
		}
	}
	if track == nil {
		return nil, fmt.Errorf("Telegram MP4 has no matching media track")
	}
	var firstMovie, firstMedia int
	firstMovie, firstMedia = -1, -1
	for i, box := range asset.Children {
		switch box := box.(type) {
		case *mp4.MoovBox:
			firstMovie = i
		case *mp4.MdatBox:
			if firstMedia == -1 && box.Size() > box.HeaderSize() {
				firstMedia = i
			}
		}
	}
	duration := mp4TrackDuration(asset, track)
	if firstMedia < 0 || duration <= 0 {
		return nil, fmt.Errorf("Telegram MP4 has no playable media")
	}
	if !video {
		if playable := gaplessAACDuration(asset.Moov, track); playable > 0 && playable < duration {
			duration = playable
		}
	}
	return &wire.FileMedia{Duration: duration, Width: width, Height: height,
		Silent: video && audioTrack == nil, Streamable: video && firstMovie < firstMedia}, nil
}

func gaplessAACDuration(movie *mp4.MoovBox, track *mp4.TrakBox) time.Duration {
	clock := track.Mdia.Mdhd
	for _, item := range mp4Children(movie, "udta", "meta", "ilst") {
		if item.Type() != "----" {
			continue
		}
		var name, domain string
		var text []byte
		for _, child := range mp4Children(item) {
			switch box := child.(type) {
			case *mp4.NameBox:
				name = box.Name
			case *mp4.MeanBox:
				domain = box.Domain
			case *mp4.DataBox:
				text = box.Data
			}
		}
		if domain != "com.apple.iTunes" || name != "iTunSMPB" || len(text) > 512 {
			continue
		}
		fields := strings.Fields(string(text))
		if len(fields) < 4 {
			continue
		}
		delay, delayErr := strconv.ParseUint(fields[1], 16, 64)
		padding, paddingErr := strconv.ParseUint(fields[2], 16, 64)
		playable, sampleErr := strconv.ParseUint(fields[3], 16, 64)
		if delayErr == nil && paddingErr == nil && sampleErr == nil &&
			playable <= clock.Duration && delay <= clock.Duration-playable && padding == clock.Duration-playable-delay {
			return mediaDuration(playable, uint64(clock.Timescale))
		}
	}
	return 0
}

func mp4Children(box mp4.Box, path ...string) []mp4.Box {
	for _, name := range path {
		var found mp4.Box
		container, ok := box.(mp4.ContainerBox)
		if !ok {
			return nil
		}
		for _, child := range container.GetChildren() {
			if child.Type() == name {
				found = child
				break
			}
		}
		box = found
	}
	if container, ok := box.(mp4.ContainerBox); ok {
		return container.GetChildren()
	}
	return nil
}

func isAAC(description *mp4.StsdBox) bool {
	entry := description.Mp4a
	if len(description.Children) != 1 || entry == nil || entry.Esds == nil {
		return false
	}
	config := entry.Esds.DecConfigDescriptor
	if config == nil || config.ObjectType != mp4.ObjectTypeAAC || config.DecSpecificInfo == nil {
		return false
	}
	header, err := aac.DecodeAudioSpecificConfigHeader(bytes.NewReader(config.DecSpecificInfo.DecConfig))
	if err != nil {
		return false
	}
	switch header.ObjectType {
	case aac.AACMain, aac.AAClc, aac.HEAACv1, aac.HEAACv2:
		return true
	default:
		return false
	}
}

func mp4TrackDuration(asset *mp4.File, track *mp4.TrakBox) time.Duration {
	media := track.Mdia.Mdhd
	if !asset.IsFragmented() {
		samples := track.Mdia.Minf.Stbl.Stts
		if samples == nil || len(samples.SampleCount) == 0 || samples.SampleCount[0] == 0 {
			return 0
		}
		if duration := mediaDuration(track.Tkhd.Duration, uint64(asset.Moov.Mvhd.Timescale)); duration > 0 {
			return duration
		}
		return mediaDuration(media.Duration, uint64(media.Timescale))
	}
	var defaultDuration uint32
	if asset.Moov.Mvex != nil {
		if defaults, ok := asset.Moov.Mvex.GetTrex(track.Tkhd.TrackID); ok {
			defaultDuration = defaults.DefaultSampleDuration
		}
	}
	start, end := uint64(math.MaxUint64), uint64(0)
	for _, segment := range asset.Segments {
		for _, fragment := range segment.Fragments {
			if fragment.Moof == nil || fragment.Mdat == nil || fragment.Mdat.Size() <= fragment.Mdat.HeaderSize() {
				continue
			}
			for _, part := range fragment.Moof.Trafs {
				if part.Tfhd == nil || part.Tfhd.TrackID != track.Tkhd.TrackID {
					continue
				}
				baseTime := end
				if part.Tfdt != nil {
					baseTime = part.Tfdt.BaseMediaDecodeTime()
				}
				partDuration := defaultDuration
				if part.Tfhd.HasDefaultSampleDuration() {
					partDuration = part.Tfhd.DefaultSampleDuration
				}
				fragmentEnd := baseTime
				for _, run := range part.Truns {
					duration := run.Duration(partDuration)
					if duration > math.MaxUint64-fragmentEnd {
						return 0
					}
					fragmentEnd += duration
				}
				if fragmentEnd > baseTime {
					start, end = min(start, baseTime), max(end, fragmentEnd)
				}
			}
		}
	}
	if end <= start {
		return 0
	}
	return mediaDuration(end-start, uint64(media.Timescale))
}

func mp3Duration(ctx context.Context, data []byte) (time.Duration, error) {
	for bytes.HasPrefix(data, []byte("ID3")) {
		if len(data) < 10 {
			return 0, fmt.Errorf("truncated MP3 tag")
		}
		size := 0
		for _, b := range data[6:10] {
			if b >= 128 {
				return 0, fmt.Errorf("invalid MP3 tag")
			}
			size = (size << 7) | int(b)
		}
		end := 10 + size
		if data[3] == 4 && data[5]&0x10 != 0 {
			end += 10
		}
		if end > len(data) {
			return 0, fmt.Errorf("truncated MP3 tag")
		}
		data = data[end:]
	}
	if len(data) >= 128 && string(data[len(data)-128:len(data)-125]) == "TAG" {
		data = data[:len(data)-128]
	}
	reader := bytes.NewReader(data)
	decoder := mp3.NewDecoder(reader)
	var frame mp3.Frame
	var duration time.Duration
	for reader.Len() != 0 {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		var skipped int
		if err := decoder.Decode(&frame, &skipped); err != nil || skipped != 0 ||
			frame.Header().Layer() != mp3.Layer3 || frame.Header().BitRate() <= 0 {
			return 0, fmt.Errorf("Telegram music requires a valid MP3 or AAC M4A")
		}
		duration += frame.Duration()
	}
	if duration <= 0 || duration > math.MaxInt32*time.Second {
		return 0, fmt.Errorf("Telegram MP3 duration is out of range")
	}
	return duration, nil
}
