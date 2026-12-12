package process

import (
	"bytes"
	"testing"
)

func TestBoundedOutputMarksTruncationOnlyAfterDiscardingAByte(t *testing.T) {
	const limit = 8 << 20
	var output boundedOutput
	prefix := bytes.Repeat([]byte{'x'}, limit-1)
	for _, data := range [][]byte{prefix, {'y'}, {}} {
		if n, err := output.Write(data); n != len(data) || err != nil || output.truncated {
			t.Fatalf("writing within the limit returned %d, %v, truncated %t", n, err, output.truncated)
		}
	}
	if n, err := output.Write([]byte("discarded")); n != len("discarded") || err != nil || !output.truncated {
		t.Fatalf("writing past the limit returned %d, %v, truncated %t", n, err, output.truncated)
	}
	data := output.data.Bytes()
	if len(data) != limit || data[limit-1] != 'y' || !bytes.Equal(data[:limit-1], prefix) {
		t.Error("the retained prefix differs from the first 8 MiB")
	}
}
