package phonebook

import "testing"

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
