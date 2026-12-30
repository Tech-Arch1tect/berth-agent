package archive

import (
	"fmt"
	"io"
)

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

type budgetReader struct {
	source io.Reader
	budget *extractBudget
}

func (r budgetReader) Read(p []byte) (int, error) {
	n, err := r.source.Read(p[:min(int64(len(p)), r.budget.maxBytes-r.budget.bytes+1)])
	r.budget.bytes += int64(n)
	if r.budget.bytes > r.budget.maxBytes {
		return n, fmt.Errorf("extraction stopped: archive exceeds the limit of %d bytes", r.budget.maxBytes)
	}
	return n, err
}
