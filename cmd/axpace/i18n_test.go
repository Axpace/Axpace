package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestIsKorean(t *testing.T) {
	cases := []struct {
		name       string
		axpaceLang string
		lcAll      string
		lcMessages string
		lang       string
		want       bool
	}{
		{name: "default empty", want: false},
		{name: "english lang", lang: "en_US.UTF-8", want: false},
		{name: "korean lang", lang: "ko_KR.UTF-8", want: true},
		{name: "korean lc_messages", lcMessages: "ko_KR.UTF-8", lang: "en_US.UTF-8", want: true},
		{name: "korean lc_all", lcAll: "ko_KR.UTF-8", lcMessages: "en_US.UTF-8", want: true},
		{name: "axpace_lang en overrides korean lang", axpaceLang: "en", lang: "ko_KR.UTF-8", want: false},
		{name: "axpace_lang ko overrides english lang", axpaceLang: "ko", lang: "en_US.UTF-8", want: true},
		{name: "axpace_lang case insensitive", axpaceLang: "KO_KR", want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AXPACE_LANG", tc.axpaceLang)
			t.Setenv("LC_ALL", tc.lcAll)
			t.Setenv("LC_MESSAGES", tc.lcMessages)
			t.Setenv("LANG", tc.lang)
			if got := isKorean(); got != tc.want {
				t.Fatalf("isKorean() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHelpAndVersionLocale(t *testing.T) {
	t.Setenv("AXPACE_LANG", "en")
	var enBuf bytes.Buffer
	enCmd := newRoot()
	enCmd.SetOut(&enBuf)
	enCmd.SetErr(&enBuf)
	enCmd.SetArgs([]string{"--help"})
	if err := enCmd.Execute(); err != nil {
		t.Fatalf("en --help failed: %v", err)
	}
	if !strings.Contains(enBuf.String(), "Hub where agents in Spaces") {
		t.Fatalf("expected English help output, got:\n%s", enBuf.String())
	}

	var verBuf bytes.Buffer
	verCmd := newRoot()
	verCmd.SetOut(&verBuf)
	verCmd.SetErr(&verBuf)
	verCmd.SetArgs([]string{"version"})
	if err := verCmd.Execute(); err != nil {
		t.Fatalf("version failed: %v", err)
	}
	if !strings.HasPrefix(verBuf.String(), "axpace ") {
		t.Fatalf("unexpected version output: %q", verBuf.String())
	}

	t.Setenv("AXPACE_LANG", "ko")
	var koBuf bytes.Buffer
	koCmd := newRoot()
	koCmd.SetOut(&koBuf)
	koCmd.SetErr(&koBuf)
	koCmd.SetArgs([]string{"--help"})
	if err := koCmd.Execute(); err != nil {
		t.Fatalf("ko --help failed: %v", err)
	}
	if !strings.Contains(koBuf.String(), "스페이스(작업 폴더)별 에이전트들이") {
		t.Fatalf("expected Korean help output, got:\n%s", koBuf.String())
	}
}
