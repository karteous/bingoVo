package phonebook

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// GeoInfo 描述从 phone.dat 查到的号段或区号归属地与运营商信息。
type GeoInfo struct {
	Prefix   string `json:"prefix"`
	Province string `json:"province"`
	City     string `json:"city"`
	Zip      string `json:"zip"`
	AreaCode string `json:"area_code"`
	Carrier  string `json:"carrier"`
	Virtual  bool   `json:"virtual"`
}

// Region 返回合并去重后的省市字符串（如“广东 深圳”或“北京”）。
func (g GeoInfo) Region() string {
	return formatRegion(g.Province, g.City)
}

type areaRecord struct {
	province string
	city     string
	zip      string
}

// PhoneDat 为只读并发安全的 phone.dat 二进制索引。
type PhoneDat struct {
	raw        []byte
	version    string
	indexStart int
	count      int

	areaOnce sync.Once
	areaMap  map[string]areaRecord
}

var phoneDatCardTypes = map[byte]string{
	1: "中国移动",
	2: "中国联通",
	3: "中国电信",
	4: "中国电信虚拟",
	5: "中国联通虚拟",
	6: "中国移动虚拟",
	7: "中国广电",
	8: "中国广电虚拟",
}

// ParsePhoneDat 解析并校验 phone.dat 二进制内容。
func ParsePhoneDat(raw []byte) (*PhoneDat, error) {
	if len(raw) < 8 {
		return nil, fmt.Errorf("phone.dat 长度无效（%d 字节）", len(raw))
	}
	for i := 0; i < 4; i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return nil, errors.New("phone.dat 文件头版本号无效")
		}
	}
	indexStart := int(binary.LittleEndian.Uint32(raw[4:8]))
	if indexStart < 8 || indexStart >= len(raw) || (len(raw)-indexStart)%9 != 0 {
		return nil, errors.New("phone.dat 索引区偏移或长度无效")
	}
	return &PhoneDat{
		raw:        raw,
		version:    string(raw[:4]),
		indexStart: indexStart,
		count:      (len(raw) - indexStart) / 9,
	}, nil
}

// Version 返回 4 位版本号（例如 "2502" 表示 2025-02）。
func (d *PhoneDat) Version() string {
	if d == nil {
		return ""
	}
	return d.version
}

// PrefixCount 返回索引区包含的 7 位号段总数。
func (d *PhoneDat) PrefixCount() int {
	if d == nil {
		return 0
	}
	return d.count
}

func (d *PhoneDat) indexEntry(i int) (prefix uint32, offset uint32, cardType byte, ok bool) {
	at := d.indexStart + i*9
	if at < d.indexStart || at+9 > len(d.raw) {
		return 0, 0, 0, false
	}
	prefix = binary.LittleEndian.Uint32(d.raw[at : at+4])
	offset = binary.LittleEndian.Uint32(d.raw[at+4 : at+8])
	cardType = d.raw[at+8]
	return prefix, offset, cardType, true
}

func (d *PhoneDat) recordFields(offset uint32) (province, city, zip, areaCode string, ok bool) {
	off := int(offset)
	if off < 8 || off >= d.indexStart {
		return "", "", "", "", false
	}
	rest := d.raw[off:d.indexStart]
	end := bytes.IndexByte(rest, 0)
	if end < 0 {
		return "", "", "", "", false
	}
	parts := strings.Split(string(rest[:end]), "|")
	if len(parts) > 0 {
		province = strings.TrimSpace(parts[0])
	}
	if len(parts) > 1 {
		city = strings.TrimSpace(parts[1])
	}
	if len(parts) > 2 {
		zip = strings.TrimSpace(parts[2])
	}
	if len(parts) > 3 {
		areaCode = strings.TrimSpace(parts[3])
	}
	return province, city, zip, areaCode, true
}

// LookupMobile 通过 7 位号段二分查找手机归属地与运营商。
func (d *PhoneDat) LookupMobile(digits string) (GeoInfo, bool) {
	if d == nil || len(digits) < 7 {
		return GeoInfo{}, false
	}
	prefix := digits[:7]
	key, err := strconv.ParseUint(prefix, 10, 32)
	if err != nil {
		return GeoInfo{}, false
	}
	target := uint32(key)

	lo, hi := 0, d.count-1
	for lo <= hi {
		mid := lo + (hi-lo)/2
		cand, off, cardType, ok := d.indexEntry(mid)
		if !ok {
			return GeoInfo{}, false
		}
		if cand == target {
			prov, city, zip, area, rok := d.recordFields(off)
			if !rok {
				return GeoInfo{}, false
			}
			carrier := phoneDatCardTypes[cardType]
			if carrier == "" {
				carrier = "未知"
			}
			return GeoInfo{
				Prefix:   prefix,
				Province: prov,
				City:     city,
				Zip:      zip,
				AreaCode: area,
				Carrier:  carrier,
				Virtual:  strings.Contains(carrier, "虚拟"),
			}, true
		}
		if cand < target {
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return GeoInfo{}, false
}

func (d *PhoneDat) ensureAreaMap() map[string]areaRecord {
	d.areaOnce.Do(func() {
		m := make(map[string]areaRecord, 512)
		seen := make(map[uint32]struct{}, 1024)
		for i := 0; i < d.count; i++ {
			_, off, _, ok := d.indexEntry(i)
			if !ok {
				continue
			}
			if _, dup := seen[off]; dup {
				continue
			}
			seen[off] = struct{}{}
			prov, city, zip, area, rok := d.recordFields(off)
			if !rok || area == "" {
				continue
			}
			if _, exists := m[area]; !exists {
				m[area] = areaRecord{province: prov, city: city, zip: zip}
			}
		}
		d.areaMap = m
	})
	return d.areaMap
}

// LookupLandline 利用从记录区归纳的全量区号表查询固话归属地。
func (d *PhoneDat) LookupLandline(digits string) (GeoInfo, bool) {
	if d == nil || !strings.HasPrefix(digits, "0") || len(digits) < 10 {
		return GeoInfo{}, false
	}
	m := d.ensureAreaMap()
	for _, n := range []int{3, 4} {
		if len(digits) < n {
			continue
		}
		code := digits[:n]
		if rec, ok := m[code]; ok {
			return GeoInfo{
				Prefix:   code,
				Province: rec.province,
				City:     rec.city,
				Zip:      rec.zip,
				AreaCode: code,
				Carrier:  "固话",
			}, true
		}
	}
	return GeoInfo{}, false
}

func formatRegion(province, city string) string {
	p := strings.TrimSpace(province)
	c := strings.TrimSpace(city)
	switch {
	case p != "" && c != "" && p != c:
		return p + " " + c
	case p != "":
		return p
	default:
		return c
	}
}

func getPhoneDat() *PhoneDat {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return activeDat
}

// SetPhoneDat 热替换当前生效的 phone.dat 实例。
func SetPhoneDat(dat *PhoneDat) {
	if dat == nil {
		return
	}
	stateMu.Lock()
	activeDat = dat
	stateMu.Unlock()
}

func loadPhoneDatFromDisk(dir string) {
	if dir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "phone.dat"))
	if err != nil || len(raw) < 8 {
		return
	}
	dat, err := ParsePhoneDat(raw)
	if err != nil {
		return
	}
	SetPhoneDat(dat)
}
