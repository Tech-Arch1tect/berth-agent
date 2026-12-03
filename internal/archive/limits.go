package archive

import "fmt"

const MaxExtractEntries = 100000

type extractBudget struct {
	maxBytes   int64
	maxEntries int64
	bytes      int64
	entries    int64
}

func (b *extractBudget) countEntry() error {
	b.entries++
	if b.entries > b.maxEntries {
		return fmt.Errorf("extraction stopped: archive exceeds the limit of %d entries", b.maxEntries)
	}
	return nil
}

func (b *extractBudget) remainingBytes() int64 {
	return max(b.maxBytes-b.bytes, 0)
}

func (b *extractBudget) addBytes(n int64) error {
	b.bytes += n
	if b.bytes > b.maxBytes {
		return fmt.Errorf("extraction stopped: archive exceeds the limit of %d bytes", b.maxBytes)
	}
	return nil
}
