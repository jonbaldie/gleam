package cachepolicy

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCanStoreResponseVarySemantics(t *testing.T) {
	cases := []struct {
		name        string
		varyValues  []string
		varyHeaders []string
		want        bool
	}{
		{
			name:        "empty vary allowed with empty config",
			varyValues:  nil,
			varyHeaders: nil,
			want:        true,
		},
		{
			name:        "star rejected even when present in config",
			varyValues:  []string{"*"},
			varyHeaders: []string{"*", "Cookie"},
			want:        false,
		},
		{
			name:        "case insensitive and trimmed config entries match",
			varyValues:  []string{"accept-encoding,  X-Custom "},
			varyHeaders: []string{"  Accept-Encoding  ", "x-custom"},
			want:        true,
		},
		{
			name:        "multi-value Vary headers all checked",
			varyValues:  []string{"Cookie", "Authorization"},
			varyHeaders: []string{"Cookie", "Authorization"},
			want:        true,
		},
		{
			name:        "multi-value Vary rejects uncovered second line",
			varyValues:  []string{"Cookie", "Accept-Language"},
			varyHeaders: []string{"Cookie", "Authorization"},
			want:        false,
		},
		{
			name:        "uncovered Vary header rejected",
			varyValues:  []string{"Cookie, Accept-Language"},
			varyHeaders: []string{"Cookie", "Authorization"},
			want:        false,
		},
		{
			name:        "blank tokens ignored",
			varyValues:  []string{" , Cookie , , "},
			varyHeaders: []string{"Cookie"},
			want:        true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hdr := http.Header{}
			for _, v := range tc.varyValues {
				hdr.Add("Vary", v)
			}
			if got := CanStoreResponse(http.StatusOK, hdr, tc.varyHeaders, false); got != tc.want {
				t.Fatalf("CanStoreResponse = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCanStoreResponseVaryMatchPositionIndependent(t *testing.T) {
	const (
		cfgCount   = 500
		varyTokens = 2000
		reps       = 10
	)
	varyCfg := make([]string, cfgCount)
	for i := range varyCfg {
		varyCfg[i] = fmt.Sprintf("X-Vary-Cfg-%04d", i)
	}

	makeHeader := func(target string) http.Header {
		tokens := make([]string, varyTokens)
		for i := range tokens {
			tokens[i] = target
		}
		return http.Header{"Vary": {strings.Join(tokens, ", ")}}
	}

	firstHdr := makeHeader(varyCfg[0])
	lastHdr := makeHeader(varyCfg[len(varyCfg)-1])

	measure := func(h http.Header) time.Duration {
		start := time.Now()
		for i := 0; i < reps; i++ {
			if !CanStoreResponse(http.StatusOK, h, varyCfg, false) {
				t.Fatal("expected storable response")
			}
		}
		return time.Since(start)
	}

	const samples = 5
	firstSamples := make([]time.Duration, samples)
	lastSamples := make([]time.Duration, samples)
	for s := 0; s < samples; s++ {
		firstSamples[s] = measure(firstHdr)
		lastSamples[s] = measure(lastHdr)
	}
	slices.Sort(firstSamples)
	slices.Sort(lastSamples)
	firstDur := firstSamples[samples/2]
	lastDur := lastSamples[samples/2]
	if lastDur > firstDur*5+2*time.Millisecond {
		t.Fatalf("match-last median took %v vs match-first %v (ratio %.1fx); expected O(V+M) match-position-independent lookup",
			lastDur, firstDur, float64(lastDur)/float64(max(firstDur, time.Nanosecond)))
	}
}
