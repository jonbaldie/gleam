package cache

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestEncode_InvalidStatus(t *testing.T) {

	// Status < 100
	item := CacheItem{Status: 99}
	if _, err := encodeCacheItem(item); err == nil || !strings.Contains(err.Error(), "invalid status code") {
		t.Errorf("Expected invalid status code error, got %v", err)
	}

	// Status > 999
	item = CacheItem{Status: 1000}
	if _, err := encodeCacheItem(item); err == nil || !strings.Contains(err.Error(), "invalid status code") {
		t.Errorf("Expected invalid status code error, got %v", err)
	}

	// Status 100 and 999 are valid
	item = CacheItem{Status: 100}
	if _, err := encodeCacheItem(item); err != nil {
		t.Errorf("Status 100 should be valid, got %v", err)
	}
	item = CacheItem{Status: 999}
	if _, err := encodeCacheItem(item); err != nil {
		t.Errorf("Status 999 should be valid, got %v", err)
	}
}

type failingWriter struct {
	failAfter int
	written   int
	failed    bool
}

func (f *failingWriter) Write(p []byte) (int, error) {
	if f.failed {
		panic("Write called after returning error!")
	}
	if f.written+len(p) > f.failAfter {
		f.failed = true
		return 0, fmt.Errorf("mock write error")
	}
	f.written += len(p)
	return len(p), nil
}

func TestEncodeTo_WriteErrors(t *testing.T) {
	item := CacheItem{
		Content: []byte("test"),
		Header:  http.Header{"X-Test": {"val1", "val2"}},
		Status:  200,
	}

	// Figure out total size
	var buf bytes.Buffer
	_ = encodeTo(&buf, item)
	total := buf.Len()

	for i := 0; i < total; i++ {
		w := &failingWriter{failAfter: i}
		err := encodeTo(w, item)
		if err == nil {
			t.Fatalf("Expected error when failing after %d bytes", i)
		}
	}
}

func TestDecode_InvalidStatus(t *testing.T) {

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
	_, _ = buf.Write([]byte("test"))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(99))

	encoded := base64.StdEncoding.EncodeToString(buf.Bytes())
	if _, err := decodeCacheItem([]byte(encoded)); err == nil || !strings.Contains(err.Error(), "invalid status code") {
		t.Errorf("Expected invalid status code error, got %v", err)
	}

	buf.Reset()
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
	_, _ = buf.Write([]byte("test"))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1000))
	encoded = base64.StdEncoding.EncodeToString(buf.Bytes())
	if _, err := decodeCacheItem([]byte(encoded)); err == nil || !strings.Contains(err.Error(), "invalid status code") {
		t.Errorf("Expected invalid status code error, got %v", err)
	}
}

func TestDecode_Truncated(t *testing.T) {

	item := CacheItem{
		Content: []byte("test"),
		Header:  http.Header{"X-Test": {"val1"}},
		Status:  200,
	}
	encoded, _ := encodeCacheItem(item)
	decoded, _ := base64.StdEncoding.DecodeString(string(encoded))

	// The trailing StoredAt and Trailer fields are optional, so payloads cut
	// back to either boundary are valid entries in an earlier format rather
	// than truncations.
	storedAtBytes, err := item.StoredAt.MarshalBinary()
	if err != nil {
		t.Fatalf("marshal StoredAt: %v", err)
	}
	withoutStoredAt := len(decoded) - (4 + len(storedAtBytes))
	withoutTrailer := withoutStoredAt - 4

	for i := 1; i < len(decoded); i++ {
		trunc := base64.StdEncoding.EncodeToString(decoded[:i])
		_, err := decodeCacheItem([]byte(trunc))
		if err == nil && i != withoutStoredAt && i != withoutTrailer {
			t.Fatalf("Expected error for truncated payload at length %d", i)
		}
	}
}

type rawHeaderEntry struct {
	key    string
	values []string
}

func writeRawHeaderEntries(t *testing.T, buf *bytes.Buffer, entries []rawHeaderEntry) {
	t.Helper()
	if err := writeU32(buf, uint32(len(entries))); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if err := writeHeaderEntry(buf, entry.key, entry.values); err != nil {
			t.Fatal(err)
		}
	}
}

func encodeLegacyRawItem(t *testing.T, headerEntries, trailerEntries []rawHeaderEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := writeSized(&buf, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if err := writeU32(&buf, 200); err != nil {
		t.Fatal(err)
	}
	writeRawHeaderEntries(t, &buf, headerEntries)
	if err := encodeTime(&buf, time.Time{}); err != nil {
		t.Fatal(err)
	}
	writeRawHeaderEntries(t, &buf, trailerEntries)
	if err := encodeTime(&buf, time.Time{}); err != nil {
		t.Fatal(err)
	}
	return []byte(base64.StdEncoding.EncodeToString(buf.Bytes()))
}

func TestDecode_TrailingGarbageRejected(t *testing.T) {
	encoded := encodeLegacyRawItem(t,
		[]rawHeaderEntry{{key: "Cache-Control", values: []string{"public"}}},
		nil,
	)
	raw, err := base64.StdEncoding.DecodeString(string(encoded))
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, []byte("GARBAGE unlucky")...)
	if _, err := decodeCacheItem([]byte(base64.StdEncoding.EncodeToString(raw))); err == nil || !strings.Contains(err.Error(), "trailing") {
		t.Fatalf("expected trailing-bytes error, got %v", err)
	}
}

func TestDecode_DuplicateHeaderKeyRejected(t *testing.T) {
	tests := []struct {
		name           string
		headerEntries  []rawHeaderEntry
		trailerEntries []rawHeaderEntry
	}{
		{
			name: "duplicate header key",
			headerEntries: []rawHeaderEntry{
				{key: "Cache-Control", values: []string{"no-store"}},
				{key: "Cache-Control", values: []string{"public"}},
			},
		},
		{
			name: "duplicate trailer key",
			headerEntries: []rawHeaderEntry{
				{key: "Cache-Control", values: []string{"public"}},
			},
			trailerEntries: []rawHeaderEntry{
				{key: "X-Trailer", values: []string{"one"}},
				{key: "X-Trailer", values: []string{"two"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encoded := encodeLegacyRawItem(t, tt.headerEntries, tt.trailerEntries)
			if _, err := decodeCacheItem(encoded); err == nil || !strings.Contains(err.Error(), "duplicate") {
				t.Fatalf("expected duplicate-key error, got %v", err)
			}
		})
	}
}

func TestReadCount_Exceeds(t *testing.T) {
	reader := bytes.NewReader([]byte{0xff, 0xff, 0xff, 0xff, 0x00})
	n, err := readCount(reader)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("Expected exceeds error, got %v", err)
	}
	if n != 0 {
		t.Fatalf("Expected n=0 on error, got %v", n)
	}

	reader = bytes.NewReader([]byte{})
	n, err = readCount(reader)
	if err == nil {
		t.Errorf("Expected EOF error")
	}
	if n != 0 {
		t.Fatalf("Expected n=0 on error, got %v", n)
	}
}

func TestReadCount_UnexpectedEOF(t *testing.T) {
	reader := bytes.NewReader([]byte{0x01, 0x02})
	n, err := readCount(reader)
	if err == nil {
		t.Fatalf("Expected EOF error")
	}
	if n != 0 {
		t.Fatalf("Expected n=0 on error, got %v", n)
	}
}
