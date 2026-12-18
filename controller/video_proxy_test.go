package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
)

func TestShouldSkipVideoURLSSRFValidation(t *testing.T) {
	cases := []struct {
		mode model.VideoFetchMode
		want bool
	}{
		{model.VideoFetchModeChannelDownload, true},
		{model.VideoFetchModeProviderContent, true},
		{model.VideoFetchModeDirectURL, false},
		{"", false},
	}

	for _, tc := range cases {
		if got := shouldSkipVideoURLSSRFValidation(tc.mode); got != tc.want {
			t.Fatalf("mode=%q: got %v, want %v", tc.mode, got, tc.want)
		}
	}
}
