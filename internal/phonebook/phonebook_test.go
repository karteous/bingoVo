package phonebook

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLookupYellowpages(t *testing.T) {
	info, ok := Lookup("95588")
	if !ok {
		t.Fatal("expected 95588 to match yellowpages")
	}
	if info.Source != "yellowpages" {
		t.Fatalf("expected source yellowpages, got %q", info.Source)
	}
	if info.Name == "" || info.Tag == "" {
		t.Fatalf("expected non-empty name and tag, got %+v", info)
	}
	if info.Logo == "" || !strings.HasPrefix(info.AvatarURL, "/api/phonebook/logos/") {
		t.Fatalf("expected logo and avatar_url, got %+v", info)
	}
	if data, ok := LogoData(info.Logo); !ok || len(data) < 8 {
		t.Fatalf("expected LogoData(%q) to succeed", info.Logo)
	}
	if _, ok := LogoData("../secret.png"); ok {
		t.Fatal("expected LogoData to reject path traversal")
	}

	// 95/96 长号回落到服务短号前缀
	info2, ok := Lookup("010-95588123")
	if !ok {
		t.Fatal("expected 010-95588123 to match")
	}
	if info2.Source != "yellowpages" && info2.Risk != "telemarketing" {
		t.Fatalf("unexpected result for 010-95588123: %+v", info2)
	}
}

func TestLookupRules(t *testing.T) {
	cases := []struct {
		number   string
		wantRisk string
		wantPart string
	}{
		{"+86 13800138000", "", "中国移动"},
		{"17012345678", "virtual", "虚拟运营商"},
		{"95012345", "telemarketing", "95外呼号段"},
		{"+1-650-555-0100", "international", "美国/加拿大"},
		{"0085223456789", "international", "中国香港"},
		{"010-62531111", "", "北京"},
		{"0755-88886666", "", "深圳"},
		{"4008123456", "service", "400企业热线"},
		{"106901234567", "service", "106短信通道"},
	}

	for _, tc := range cases {
		info, ok := Lookup(tc.number)
		if !ok {
			t.Fatalf("expected %q to match", tc.number)
		}
		if info.Risk != tc.wantRisk {
			t.Fatalf("%q: expected risk %q, got %q (%+v)", tc.number, tc.wantRisk, info.Risk, info)
		}
		if info.Tag == "" {
			t.Fatalf("%q: expected non-empty tag", tc.number)
		}
	}
}

func TestLookupSMS(t *testing.T) {
	info, ok := LookupSMS("106912345678", "【中国工商银行】您尾号1234的账户余额变动。")
	if !ok {
		t.Fatal("expected sms lookup to succeed")
	}
	if info.Source != "sms_signature" {
		t.Fatalf("expected sms_signature, got %q (%+v)", info.Source, info)
	}
	if info.Name == "" {
		t.Fatalf("expected non-empty org name, got %+v", info)
	}
}

func TestCheckAndUpdateFromTarGz(t *testing.T) {
	// Save and restore global index/dataDir/baseURLs after test.
	prevIdx := getIndex()
	prevDir := getDataDir()
	prevDat := getPhoneDat()
	prevAPI := githubAPIBase
	prevCode := githubCodeloadBase
	prevDatURL := phoneDatDefaultURL
	defer func() {
		setActiveIndex(prevIdx)
		stateMu.Lock()
		activeDat = prevDat
		stateMu.Unlock()
		Init(prevDir)
		githubAPIBase = prevAPI
		githubCodeloadBase = prevCode
		phoneDatDefaultURL = prevDatURL
	}()

	// Create a valid 2x2 PNG.
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}

	// Build tar.gz archive matching metowolf/vCards layout.
	var tarBuf bytes.Buffer
	gz := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gz)
	addFile := func(name string, data []byte) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(data)
	}
	yamlBody := []byte("basic:\n  organization: 测试银行\n  cellPhone:\n    - 95999\n")
	addFile("vCards-abcdef1/data/银行/测试银行.yaml", yamlBody)
	addFile("vCards-abcdef1/data/银行/测试银行.png", pngBuf.Bytes())
	_ = tw.Close()
	_ = gz.Close()

	rawDat := buildSyntheticPhoneDat("2502", []syntheticDatRow{
		{prefix: 1380013, province: "北京", city: "北京", zip: "100000", areaCode: "010", cardType: 1},
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/commits"):
			_ = json.NewEncoder(w).Encode([]map[string]string{{"sha": "abcdef1234567890"}})
		case strings.Contains(r.URL.Path, "/tar.gz/abcdef1234567890"):
			_, _ = w.Write(tarBuf.Bytes())
		case strings.HasSuffix(r.URL.Path, "/phone.dat"):
			_, _ = w.Write(rawDat)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	githubAPIBase = srv.URL
	githubCodeloadBase = srv.URL
	phoneDatDefaultURL = srv.URL + "/phone.dat"
	Init(t.TempDir())

	res, err := CheckAndUpdate(context.Background(), DefaultUpdateConfig(), true)
	if err != nil {
		t.Fatalf("CheckAndUpdate failed: %v", err)
	}
	if !res.Updated || res.Revision != "abcdef1" || res.OrgCount != 1 || res.LogoCount != 1 || !res.DatUpdated || res.DatVersion != "2502" {
		t.Fatalf("unexpected update result: %+v", res)
	}

	info, ok := Lookup("95999")
	if !ok || info.Name != "测试银行" || info.Logo == "" {
		t.Fatalf("expected updated org 95999, got ok=%v info=%+v", ok, info)
	}
	if logoBytes, ok := LogoData(info.Logo); !ok || len(logoBytes) == 0 {
		t.Fatalf("expected updated logo %q to be readable", info.Logo)
	}
}
