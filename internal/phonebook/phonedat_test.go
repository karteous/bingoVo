package phonebook

import (
	"bytes"
	"encoding/binary"
	"testing"
)

type syntheticDatRow struct {
	prefix   uint32
	province string
	city     string
	zip      string
	areaCode string
	cardType byte
}

func buildSyntheticPhoneDat(version string, rows []syntheticDatRow) []byte {
	var recBuf bytes.Buffer
	offsets := make([]uint32, len(rows))
	for i, r := range rows {
		offsets[i] = uint32(8 + recBuf.Len())
		recBuf.WriteString(r.province + "|" + r.city + "|" + r.zip + "|" + r.areaCode)
		recBuf.WriteByte(0)
	}
	indexStart := uint32(8 + recBuf.Len())

	var out bytes.Buffer
	out.WriteString(version)
	_ = binary.Write(&out, binary.LittleEndian, indexStart)
	out.Write(recBuf.Bytes())
	for i, r := range rows {
		_ = binary.Write(&out, binary.LittleEndian, r.prefix)
		_ = binary.Write(&out, binary.LittleEndian, offsets[i])
		out.WriteByte(r.cardType)
	}
	return out.Bytes()
}

func TestPhoneDatParseAndLookup(t *testing.T) {
	raw := buildSyntheticPhoneDat("2502", []syntheticDatRow{
		{prefix: 1380013, province: "北京", city: "北京", zip: "100000", areaCode: "010", cardType: 1},
		{prefix: 1651234, province: "北京", city: "北京", zip: "100000", areaCode: "010", cardType: 6},
		{prefix: 1891234, province: "广东", city: "深圳", zip: "518000", areaCode: "0755", cardType: 3},
		{prefix: 1921000, province: "上海", city: "上海", zip: "200000", areaCode: "021", cardType: 7},
	})

	dat, err := ParsePhoneDat(raw)
	if err != nil {
		t.Fatalf("ParsePhoneDat failed: %v", err)
	}
	if dat.Version() != "2502" || dat.PrefixCount() != 4 {
		t.Fatalf("unexpected version/count: %s / %d", dat.Version(), dat.PrefixCount())
	}

	g1, ok := dat.LookupMobile("18912349999")
	if !ok || g1.Province != "广东" || g1.City != "深圳" || g1.AreaCode != "0755" || g1.Carrier != "中国电信" || g1.Virtual {
		t.Fatalf("unexpected 1891234 lookup: %+v ok=%v", g1, ok)
	}
	if g1.Region() != "广东 深圳" {
		t.Fatalf("expected region 广东 深圳, got %q", g1.Region())
	}

	g2, ok := dat.LookupMobile("16512340000")
	if !ok || !g2.Virtual || g2.Carrier != "中国移动虚拟" || g2.Region() != "北京" {
		t.Fatalf("unexpected virtual lookup: %+v ok=%v", g2, ok)
	}

	g3, ok := dat.LookupMobile("19210008888")
	if !ok || g3.Carrier != "中国广电" {
		t.Fatalf("unexpected 192 lookup: %+v ok=%v", g3, ok)
	}

	l1, ok := dat.LookupLandline("01088889999")
	if !ok || l1.Province != "北京" || l1.AreaCode != "010" || l1.Carrier != "固话" {
		t.Fatalf("unexpected 010 landline lookup: %+v ok=%v", l1, ok)
	}
	l2, ok := dat.LookupLandline("075588886666")
	if !ok || l2.City != "深圳" || l2.AreaCode != "0755" {
		t.Fatalf("unexpected 0755 landline lookup: %+v ok=%v", l2, ok)
	}

	if _, err := ParsePhoneDat([]byte("bad")); err == nil {
		t.Fatal("expected error for invalid phone.dat")
	}
}
