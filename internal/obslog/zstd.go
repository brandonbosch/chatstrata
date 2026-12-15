package obslog

import (
	"bytes"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// zstdConcurrency bounds the encoder and decoder pools. Encoding happens on
// the collector path, one segment at a time; the library default of
// GOMAXPROCS internal encoders each retains a history buffer sized by the
// largest input, which measured ~224 MiB for 14 encoders on 16 MiB segments.
const (
	zstdConcurrency = 1
	zstdWindowSize  = 1 << 20
	// zstdEncodeAllMax is the largest input sent through the pooled EncodeAll
	// path. Larger records stream through an encoder whose history is bounded
	// by the window instead of the input length.
	zstdEncodeAllMax = 1 << 20
)

var (
	encoderOnce sync.Once
	encoder     *zstd.Encoder
	decoderOnce sync.Once
	decoder     *zstd.Decoder
)

func zstdEncoder() *zstd.Encoder {
	encoderOnce.Do(func() {
		encoder, _ = zstd.NewWriter(nil,
			zstd.WithEncoderConcurrency(zstdConcurrency),
			zstd.WithEncoderLevel(zstd.SpeedFastest),
			zstd.WithWindowSize(zstdWindowSize))
	})
	return encoder
}

func zstdDecoder() *zstd.Decoder {
	decoderOnce.Do(func() {
		decoder, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(zstdConcurrency))
	})
	return decoder
}

// compressContent returns a zstd frame for content. Small records use the
// pooled encoder; large ones use a streaming encoder so the retained history
// stays bounded by the window rather than the record size.
func compressContent(content []byte) ([]byte, error) {
	if len(content) <= zstdEncodeAllMax {
		return zstdEncoder().EncodeAll(content, nil), nil
	}
	var buf bytes.Buffer
	enc, err := zstd.NewWriter(&buf,
		zstd.WithEncoderConcurrency(zstdConcurrency),
		zstd.WithEncoderLevel(zstd.SpeedFastest),
		zstd.WithWindowSize(zstdWindowSize))
	if err != nil {
		return nil, fmt.Errorf("create zstd encoder: %w", err)
	}
	if _, err := enc.Write(content); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("compress observation: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("finish observation compression: %w", err)
	}
	return buf.Bytes(), nil
}
