package main

import (
	"runtime/debug"
	"strings"
	"testing"
)

func TestVersionFrom(t *testing.T) {
	withRevision := func(revision string) *debug.BuildInfo {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: revision},
		}}
	}
	tests := []struct {
		name     string
		injected string
		info     *debug.BuildInfo
		want     string
	}{
		{
			name:     "injected string wins over build info",
			injected: "v0.2.0",
			info:     withRevision(strings.Repeat("a", 40)),
			want:     "v0.2.0",
		},
		{
			name: "embedded VCS revision names the commit",
			info: withRevision(strings.Repeat("b", 40)),
			want: "dev-bbbbbbbb",
		},
		{
			name: "no build info",
			info: nil,
			want: "undefined",
		},
		{
			name: "build info without a VCS revision",
			info: &debug.BuildInfo{},
			want: "undefined",
		},
		{
			name: "VCS revision too short to identify a commit",
			info: withRevision("abc1234"),
			want: "undefined",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := versionFrom(tt.injected, tt.info); got != tt.want {
				t.Errorf("versionFrom(%q, info) = %q, want %q", tt.injected, got, tt.want)
			}
		})
	}
}
