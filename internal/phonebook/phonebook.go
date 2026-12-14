package phonebook

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
)

//go:embed yellowpages.json
var yellowpagesData []byte

// Info 描述一次离线号码识别的结构化结果。
type Info struct {
	Number   string `json:"number,omitempty"`
	Name     string `json:"name,omitempty"`
	Label    string `json:"label,omitempty"`
	Category string `json:"category,omitempty"`
	Region   string `json:"region,omitempty"`
	Carrier  string `json:"carrier,omitempty"`
	Risk     string `json:"risk,omitempty"`
	Source   string `json:"source,omitempty"`
	Tag      string `json:"tag,omitempty"`
}

type yellowpagesFile struct {
	Source string           `json:"source"`
	Orgs   []yellowpagesOrg `json:"orgs"`
}

type yellowpagesOrg struct {
	Name     string              `json:"name"`
	Category string              `json:"category"`
	Numbers  []yellowpagesNumber `json:"numbers"`
}

type yellowpagesNumber struct {
	Number string `json:"number"`
	Label  string `json:"label"`
}

type entry struct {
	org   string
	cat   string
	label string
}

type index struct {
	exact    map[string]entry
	prefix95 map[string]entry
	sigs     map[string]entry
}

var (
	idxOnce sync.Once
	idxInst *index
)

func getIndex() *index {
	idxOnce.Do(func() {
		idxInst = buildIndex(yellowpagesData)
	})
	return idxInst
}

func buildIndex(raw []byte) *index {
	idx := &index{
		exact:    make(map[string]entry),
		prefix95: make(map[string]entry),
		sigs:     make(map[string]entry),
	}
	if len(raw) == 0 {
		return idx
	}
	var doc yellowpagesFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return idx
	}
	for _, org := range doc.Orgs {
		name := strings.TrimSpace(org.Name)
		if name == "" {
			continue
		}
		if _, exists := idx.sigs[name]; !exists {
			idx.sigs[name] = entry{org: name, cat: org.Category}
		}
		for _, num := range org.Numbers {
			k := Key(num.Number)
			if k == "" {
				continue
			}
			e := entry{
				org:   name,
				cat:   org.Category,
				label: strings.TrimSpace(num.Label),
			}
			if _, exists := idx.exact[k]; !exists {
				idx.exact[k] = e
			}
			if isService(k) {
				if _, exists := idx.prefix95[k]; !exists {
					idx.prefix95[k] = e
				}
			}
		}
	}
	return idx
}

// Key 将原始号码归一化为便于国内索引匹配的数字串。
func Key(number string) string {
	s := strings.TrimSpace(number)
	if s == "" {
		return ""
	}
	digits := keepDigits(s)
	if digits == "" {
		return ""
	}
	if strings.HasPrefix(s, "+86") && len(digits) > 2 {
		digits = digits[2:]
	} else if strings.HasPrefix(digits, "0086") && len(digits) > 4 {
		digits = digits[4:]
	}
	if !strings.HasPrefix(digits, "1") &&
		!strings.HasPrefix(digits, "0") &&
		!strings.HasPrefix(digits, "400") &&
		!strings.HasPrefix(digits, "800") &&
		!strings.HasPrefix(digits, "95") &&
		!strings.HasPrefix(digits, "96") &&
		!isService(digits) &&
		len(digits) >= 7 && len(digits) <= 8 {
		return "0" + digits
	}
	return digits
}

func keepDigits(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func isService(digits string) bool {
	return (strings.HasPrefix(digits, "95") || strings.HasPrefix(digits, "96")) &&
		len(digits) >= 5 && len(digits) <= 7
}

func stripDomesticAreaCode(digits string) string {
	if !strings.HasPrefix(digits, "0") || len(digits) < 10 {
		return ""
	}
	if strings.HasPrefix(digits, "01") || strings.HasPrefix(digits, "02") {
		if len(digits) > 3 {
			return digits[3:]
		}
		return ""
	}
	if len(digits) > 4 {
		return digits[4:]
	}
	return ""
}

// Lookup 离线识别来电/去电或联系人号码。
func Lookup(number string) (Info, bool) {
	raw := strings.TrimSpace(number)
	if raw == "" {
		return Info{}, false
	}

	// 非 +86 / 0086 的国际来电优先按国际区号识别，避免误命中本地号段规则。
	if intl, ok := lookupInternational(raw); ok {
		return intl, true
	}

	key := Key(raw)
	if key == "" {
		return Info{}, false
	}

	if yp, ok := getIndex().lookup(key); ok {
		info := Info{
			Number:   raw,
			Name:     yp.org,
			Label:    yp.label,
			Category: yp.cat,
			Risk:     "service",
			Source:   "yellowpages",
		}
		info.Tag = formatTag(info)
		return info, true
	}

	if rule, ok := lookupRule(raw, key); ok {
		rule.Tag = formatTag(rule)
		return rule, true
	}
	return Info{}, false
}

// LookupSignature 从短信正文的【签名】中识别机构。
func LookupSignature(text string) (Info, bool) {
	sig := extractSignature(text)
	if sig == "" {
		return Info{}, false
	}
	idx := getIndex()
	if e, ok := idx.sigs[sig]; ok {
		info := Info{
			Name:     e.org,
			Category: e.cat,
			Source:   "sms_signature",
		}
		info.Tag = formatTag(info)
		return info, true
	}
	for orgName, e := range idx.sigs {
		if strings.Contains(orgName, sig) || strings.Contains(sig, orgName) {
			info := Info{
				Name:     e.org,
				Category: e.cat,
				Source:   "sms_signature",
			}
			info.Tag = formatTag(info)
			return info, true
		}
	}
	return Info{
		Name:   sig,
		Source: "sms_signature",
		Tag:    sig,
	}, true
}

// LookupSMS 结合发件人号码与最新短信内容识别机构或号段归属。
func LookupSMS(sender, latestBody string) (Info, bool) {
	numInfo, hasNum := Lookup(sender)
	if hasNum && numInfo.Source == "yellowpages" {
		return numInfo, true
	}

	if !isMobileKey(Key(sender)) {
		if sigInfo, hasSig := LookupSignature(latestBody); hasSig {
			if hasNum {
				if sigInfo.Carrier == "" {
					sigInfo.Carrier = numInfo.Carrier
				}
				if sigInfo.Region == "" {
					sigInfo.Region = numInfo.Region
				}
				sigInfo.Number = numInfo.Number
			}
			sigInfo.Tag = formatTag(sigInfo)
			return sigInfo, true
		}
	}

	if hasNum {
		return numInfo, true
	}
	return Info{}, false
}

func (idx *index) lookup(key string) (entry, bool) {
	if idx == nil || key == "" {
		return entry{}, false
	}
	if e, ok := idx.exact[key]; ok {
		return e, true
	}
	if e, ok := idx.lookupPrefix95(key); ok {
		return e, true
	}
	if sub := stripDomesticAreaCode(key); sub != "" {
		if e, ok := idx.exact[sub]; ok {
			return e, true
		}
		if e, ok := idx.lookupPrefix95(sub); ok {
			return e, true
		}
	}
	return entry{}, false
}

func (idx *index) lookupPrefix95(key string) (entry, bool) {
	if strings.HasPrefix(key, "95") || strings.HasPrefix(key, "96") {
		for _, n := range []int{7, 6, 5} {
			if len(key) > n {
				if e, ok := idx.prefix95[key[:n]]; ok {
					return e, true
				}
			}
		}
	}
	return entry{}, false
}

func extractSignature(text string) string {
	s := strings.TrimSpace(text)
	if s == "" {
		return ""
	}
	if start := strings.Index(s, "【"); start >= 0 {
		rest := s[start+len("【"):]
		if end := strings.Index(rest, "】"); end > 0 {
			sig := strings.TrimSpace(rest[:end])
			if len([]rune(sig)) >= 2 && len([]rune(sig)) <= 20 {
				return sig
			}
		}
	}
	if strings.HasPrefix(s, "[") {
		if end := strings.Index(s[1:], "]"); end > 0 {
			sig := strings.TrimSpace(s[1 : 1+end])
			if len([]rune(sig)) >= 2 && len([]rune(sig)) <= 20 {
				return sig
			}
		}
	}
	return ""
}

func formatTag(info Info) string {
	var parts []string
	if info.Name != "" {
		parts = append(parts, info.Name)
	}
	if info.Label != "" && info.Label != info.Name {
		parts = append(parts, info.Label)
	}
	if len(parts) > 0 {
		if info.Category != "" && info.Label == "" {
			parts = append(parts, info.Category)
		}
		return strings.Join(parts, " · ")
	}
	if info.Region != "" {
		parts = append(parts, info.Region)
	}
	if info.Carrier != "" {
		parts = append(parts, info.Carrier)
	}
	if len(parts) > 0 {
		return strings.Join(parts, " · ")
	}
	if info.Category != "" {
		return info.Category
	}
	return ""
}
