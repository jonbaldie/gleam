package cache

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func wrapGleam1TestMetadata(rawBin []byte) []byte {
	encoded := []byte(base64.StdEncoding.EncodeToString(rawBin))
	out := make([]byte, redisFormatHeaderSize+len(encoded))
	copy(out, redisFormatMagic)
	binary.BigEndian.PutUint32(out[8:12], uint32(len(encoded)))
	binary.BigEndian.PutUint64(out[12:20], 0)
	bodyDigest := sha256.Sum256(nil)
	copy(out[52:redisFormatHeaderSize], bodyDigest[:])
	copy(out[redisFormatHeaderSize:], encoded)
	digest := sha256.New()
	_, _ = digest.Write(out[:20])
	_, _ = digest.Write(out[52 : redisFormatHeaderSize+len(encoded)])
	copy(out[20:52], digest.Sum(nil))
	return out
}

func TestDecodeHeadersRejectsImpossibleEntryCounts(t *testing.T) {
	// 16 bytes can hold at most 2 header entries (8 bytes each: 4B keyLen + 4B valuesLen).
	var headerBuf bytes.Buffer
	_ = binary.Write(&headerBuf, binary.LittleEndian, uint32(3))
	headerBuf.Write(make([]byte, 16))
	if _, err := decodeHeaders(bytes.NewReader(headerBuf.Bytes())); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("decodeHeaders count 3 with 16 bytes = %v, want exceeds error", err)
	}

	// Exact boundary: 2 one-byte-key header entries with no values fit in
	// 18 bytes (9 bytes each). Repeated keys are corruption and rejected, so
	// the boundary entries must use distinct keys.
	headerBuf.Reset()
	_ = binary.Write(&headerBuf, binary.LittleEndian, uint32(2))
	_ = writeHeaderEntry(&headerBuf, "a", nil)
	_ = writeHeaderEntry(&headerBuf, "b", nil)
	if hdr, err := decodeHeaders(bytes.NewReader(headerBuf.Bytes())); err != nil || len(hdr) != 2 {
		t.Fatalf("decodeHeaders exact boundary = (%v, %v), want 2 entries, nil", hdr, err)
	}

	// 8 bytes can hold at most 2 string values (4 bytes each: 4B valueLen).
	var valuesBuf bytes.Buffer
	_ = binary.Write(&valuesBuf, binary.LittleEndian, uint32(3))
	valuesBuf.Write(make([]byte, 8))
	if _, err := decodeHeaderValues(bytes.NewReader(valuesBuf.Bytes())); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("decodeHeaderValues count 3 with 8 bytes = %v, want exceeds error", err)
	}

	// Exact boundary: 2 empty string values fit in 8 bytes.
	valuesBuf.Reset()
	_ = binary.Write(&valuesBuf, binary.LittleEndian, uint32(2))
	valuesBuf.Write(make([]byte, 8))
	if vals, err := decodeHeaderValues(bytes.NewReader(valuesBuf.Bytes())); err != nil || len(vals) != 2 {
		t.Fatalf("decodeHeaderValues exact boundary = (%v, %v), want 2 values, nil", vals, err)
	}
}

func TestDecodeRedisItemBoundsRejectedPreallocation(t *testing.T) {
	const padBytes = 65536

	buildSingle := func(count uint32) []byte {
		var raw bytes.Buffer
		_ = binary.Write(&raw, binary.LittleEndian, uint32(0))
		_ = binary.Write(&raw, binary.LittleEndian, uint32(200))
		_ = binary.Write(&raw, binary.LittleEndian, count)
		raw.Write(bytes.Repeat([]byte{0xff}, padBytes))
		return wrapGleam1TestMetadata(raw.Bytes())
	}

	buildCompound := func(headerCount, valuesCount uint32) []byte {
		var raw bytes.Buffer
		_ = binary.Write(&raw, binary.LittleEndian, uint32(0))
		_ = binary.Write(&raw, binary.LittleEndian, uint32(200))
		_ = binary.Write(&raw, binary.LittleEndian, headerCount)
		_ = binary.Write(&raw, binary.LittleEndian, uint32(0))
		_ = binary.Write(&raw, binary.LittleEndian, valuesCount)
		raw.Write(bytes.Repeat([]byte{0xff}, padBytes-8))
		return wrapGleam1TestMetadata(raw.Bytes())
	}

	cases := []struct {
		name    string
		payload []byte
	}{
		{name: "single_header_hint_raw_len", payload: buildSingle(padBytes)},
		{name: "single_header_hint_at_wire_bound", payload: buildSingle(padBytes / 8)},
		{name: "compound_header_and_values_raw_len", payload: buildCompound(padBytes, padBytes-8)},
		{name: "compound_at_wire_bound", payload: buildCompound(padBytes/8, (padBytes-8)/4)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runtime.GC()
			var m0, m1 runtime.MemStats
			runtime.ReadMemStats(&m0)
			_, err := decodeRedisItem(tc.payload)
			runtime.ReadMemStats(&m1)
			if err == nil {
				t.Fatal("expected decode error for crafted payload")
			}
			allocBytes := m1.TotalAlloc - m0.TotalAlloc
			limit := uint64(len(tc.payload) * 3)
			if allocBytes > limit {
				t.Fatalf("decodeRedisItem allocated %d bytes for %d-byte rejected payload (%.1fx), want <= %d bytes",
					allocBytes, len(tc.payload), float64(allocBytes)/float64(len(tc.payload)), limit)
			}
		})
	}
}

func TestEncodeDecodeRedisItemLargeHeadersBeyondPreallocCap(t *testing.T) {
	const numHeaders = 300
	const numValues = 300
	hdr := make(http.Header, numHeaders)
	for i := 0; i < numHeaders; i++ {
		hdr[fmt.Sprintf("X-Key-%04d", i)] = []string{fmt.Sprintf("val-%d", i)}
	}
	bigVals := make([]string, numValues)
	for i := range bigVals {
		bigVals[i] = fmt.Sprintf("item-%d", i)
	}
	hdr["X-Many"] = bigVals

	in := CacheItem{
		Content:  []byte("payload"),
		Header:   hdr,
		Status:   http.StatusOK,
		StoredAt: time.Unix(1700000000, 0).UTC(),
	}
	encoded, err := encodeRedisItem(in)
	if err != nil {
		t.Fatalf("encodeRedisItem failed: %v", err)
	}
	out, err := decodeRedisItem(encoded)
	if err != nil {
		t.Fatalf("decodeRedisItem failed: %v", err)
	}
	if !reflect.DeepEqual(out.Header, hdr) {
		t.Fatalf("decoded headers mismatch: got %d entries, want %d", len(out.Header), len(hdr))
	}
}
