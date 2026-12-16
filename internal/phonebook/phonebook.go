package phonebook

import (
	"embed"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

//go:embed yellowpages.json logos/*.png
var embeddedFS embed.FS

var validLogoName = regexp.MustCompile(`^[a-f0-9]{8,64}\.png$`)

// Info 描述一次号码识别的结构化结果（融合离线 phone.dat、黄页与可选在线众包标记）。
type Info struct {
	Number    string      `json:"number,omitempty"`
	Name      string      `json:"name,omitempty"`
	Label     string      `json:"label,omitempty"`
	Category  string      `json:"category,omitempty"`
	Region    string      `json:"region,omitempty"`
	Province  string      `json:"province,omitempty"`
	City      string      `json:"city,omitempty"`
	Zip       string      `json:"zip,omitempty"`
	AreaCode  string      `json:"area_code,omitempty"`
	Carrier   string      `json:"carrier,omitempty"`
	Shape     string      `json:"shape,omitempty"`
	IsVirtual bool        `json:"is_virtual,omitempty"`
	Risk      string      `json:"risk,omitempty"`
	Source    string      `json:"source,omitempty"`
	Logo      string      `json:"logo,omitempty"`
	AvatarURL string      `json:"avatar_url,omitempty"`
	Tag       string      `json:"tag,omitempty"`
	Verdict   string      `json:"verdict,omitempty"`
	Reasons   []string    `json:"reasons,omitempty"`
	CrowdTags []string    `json:"crowd_tags,omitempty"`
	Online    *OnlineInfo `json:"online,omitempty"`
}

// Status 描述当前生效黄页库与离线号段库的状态。
type Status struct {
	Source           string `json:"source"`
	Revision         string `json:"revision"`
	OrgCount         int    `json:"org_count"`
	NumberCount      int    `json:"number_count"`
	LogoCount        int    `json:"logo_count"`
	UsingLocal       bool   `json:"using_local"`
	DatVersion       string `json:"dat_version"`
	DatPrefixCount   int    `json:"dat_prefix_count"`
	DatLoaded        bool   `json:"dat_loaded"`
	OnlineCacheCount int    `json:"online_cache_count"`
}

type yellowpagesFile struct {
	Source string           `json:"source"`
	Orgs   []yellowpagesOrg `json:"orgs"`
}

type yellowpagesOrg struct {
	Name     string              `json:"name"`
	Category string              `json:"category"`
	Numbers  []yellowpagesNumber `json:"numbers"`
	Logo     string              `json:"logo,omitempty"`
}

type yellowpagesNumber struct {
	Number string `json:"number"`
	Label  string `json:"label,omitempty"`
}

type entry struct {
	org   string
	cat   string
	label string
	logo  string
}

type index struct {
	source      string
	revision    string
	orgCount    int
	numberCount int
	logoCount   int
	usingLocal  bool
	exact       map[string]entry
	prefix95    map[string]entry
	sigs        map[string]entry
}

var (
	stateMu     sync.RWMutex
	activeIndex *index
	activeDat   *PhoneDat
	dataDir     string
)

func init() {
	if raw, err := embeddedFS.ReadFile("yellowpages.json"); err == nil {
		activeIndex = buildIndex(raw, false)
	}
}

// Init 配置本地数据缓存目录，并在存在有效本地数据时热加载黄页、phone.dat 与众包缓存。
func Init(dir string) {
	dir = strings.TrimSpace(dir)
	stateMu.Lock()
	dataDir = dir
	stateMu.Unlock()
	if dir == "" {
		return
	}
	loadPhoneDatFromDisk(dir)
	loadOnlineCacheFromDisk(dir)

	raw, err := os.ReadFile(filepath.Join(dir, "yellowpages.json"))
	if err != nil || len(raw) == 0 {
		return
	}
	idx := buildIndex(raw, true)
	if idx.orgCount > 0 {
		stateMu.Lock()
		activeIndex = idx
		stateMu.Unlock()
	}
}

func getDataDir() string {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return dataDir
}

func getIndex() *index {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return activeIndex
}

func setActiveIndex(idx *index) {
	if idx == nil || idx.orgCount == 0 {
		return
	}
	stateMu.Lock()
	activeIndex = idx
	stateMu.Unlock()
}

// CurrentStatus 返回当前生效黄页库与 phone.dat 的统计与版本信息。
func CurrentStatus() Status {
	idx := getIndex()
	dat := getPhoneDat()
	var st Status
	if idx != nil {
		st.Source = idx.source
		st.Revision = idx.revision
		st.OrgCount = idx.orgCount
		st.NumberCount = idx.numberCount
		st.LogoCount = idx.logoCount
		st.UsingLocal = idx.usingLocal
	}
	if dat != nil {
		st.DatVersion = dat.Version()
		st.DatPrefixCount = dat.PrefixCount()
		st.DatLoaded = true
	}
	st.OnlineCacheCount = onlineCacheCount()
	return st
}

// LogoData 读取机构头像 PNG 字节（优先读取本地更新目录，回退到内置头像）。
func LogoData(name string) ([]byte, bool) {
	name = strings.TrimSpace(name)
	if !validLogoName.MatchString(name) {
		return nil, false
	}
	if dir := getDataDir(); dir != "" {
		if data, err := os.ReadFile(filepath.Join(dir, "logos", name)); err == nil && len(data) > 0 {
			return data, true
		}
	}
	if data, err := embeddedFS.ReadFile("logos/" + name); err == nil && len(data) > 0 {
		return data, true
	}
	return nil, false
}

func avatarURLFor(logo string) string {
	if validLogoName.MatchString(logo) {
		return "/api/phonebook/logos/" + logo
	}
	return ""
}

func extractRevision(source string) string {
	if _, rev, ok := strings.Cut(strings.TrimSpace(source), "@"); ok {
		return strings.TrimSpace(rev)
	}
	return ""
}

func buildIndex(raw []byte, usingLocal bool) *index {
	idx := &index{
		usingLocal: usingLocal,
		exact:      make(map[string]entry),
		prefix95:   make(map[string]entry),
		sigs:       make(map[string]entry),
	}
	if len(raw) == 0 {
		return idx
	}
	var doc yellowpagesFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return idx
	}
	idx.source = strings.TrimSpace(doc.Source)
	idx.revision = extractRevision(idx.source)

	seenLogos := make(map[string]struct{})
	for _, org := range doc.Orgs {
		name := strings.TrimSpace(org.Name)
		if name == "" {
			continue
		}
		idx.orgCount++
		logoName := strings.TrimSpace(org.Logo)
		if validLogoName.MatchString(logoName) {
			seenLogos[logoName] = struct{}{}
		} else {
			logoName = ""
		}
		if _, exists := idx.sigs[name]; !exists {
			idx.sigs[name] = entry{org: name, cat: org.Category, logo: logoName}
		}
		for _, num := range org.Numbers {
			k := Key(num.Number)
			if k == "" {
				continue
			}
			idx.numberCount++
			e := entry{
				org:   name,
				cat:   org.Category,
				label: strings.TrimSpace(num.Label),
				logo:  logoName,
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
	idx.logoCount = len(seenLogos)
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
	} else if len(digits) == 13 && strings.HasPrefix(digits, "86") && digits[2] == '1' {
		digits = digits[2:]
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

// Lookup 仅使用内存数据（phone.dat、黄页、规则与已缓存的众包标记）识别号码，绝不阻塞网络。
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

	shape := classifyShape(key)
	geo := lookupOfflineGeo(shape, key)

	var ypPtr *entry
	if yp, ok := getIndex().lookup(key); ok {
		ypPtr = &yp
	}

	var onlinePtr *OnlineInfo
	if ypPtr == nil {
		if cached, ok := getCachedOnline(key); ok {
			onlinePtr = &cached
		}
	}

	info := decide(raw, key, shape, geo, ypPtr, onlinePtr)
	if info.Tag == "" && info.Verdict == "" {
		return Info{}, false
	}
	return info, true
}

// LookupSignature 从短信正文的【签名】中识别机构。
func LookupSignature(text string) (Info, bool) {
	sig := extractSignature(text)
	if sig == "" {
		return Info{}, false
	}
	idx := getIndex()
	if idx != nil {
		if e, ok := idx.sigs[sig]; ok {
			info := Info{
				Name:      e.org,
				Category:  e.cat,
				Source:    "sms_signature",
				Logo:      e.logo,
				AvatarURL: avatarURLFor(e.logo),
			}
			info.Tag = formatTag(info)
			return info, true
		}
		for orgName, e := range idx.sigs {
			if strings.Contains(orgName, sig) || strings.Contains(sig, orgName) {
				info := Info{
					Name:      e.org,
					Category:  e.cat,
					Source:    "sms_signature",
					Logo:      e.logo,
					AvatarURL: avatarURLFor(e.logo),
				}
				info.Tag = formatTag(info)
				return info, true
			}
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
				if sigInfo.Province == "" {
					sigInfo.Province = numInfo.Province
				}
				if sigInfo.City == "" {
					sigInfo.City = numInfo.City
				}
				if sigInfo.AreaCode == "" {
					sigInfo.AreaCode = numInfo.AreaCode
				}
				if sigInfo.Zip == "" {
					sigInfo.Zip = numInfo.Zip
				}
				if sigInfo.Shape == "" {
					sigInfo.Shape = numInfo.Shape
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
		if info.Source == "crowd" && info.Region != "" {
			parts = append(parts, info.Region)
		} else if info.Category != "" && info.Label == "" {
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

var (
	courierTagKeywords = []string{"快递", "外卖", "送餐", "闪送", "跑腿", "骑手", "配送", "速递", "物流"}
	harassTagKeywords  = []string{"骚扰", "诈骗", "高风险", "风险", "推销", "营销", "广告", "中介", "贷款", "催收", "保险", "理财", "招聘", "猎头", "房产", "培训", "作弊", "违法"}
)

func classifyShape(key string) string {
	if isMobileKey(key) {
		return "mobile"
	}
	if strings.HasPrefix(key, "0") && len(key) >= 10 && len(key) <= 12 {
		return "landline"
	}
	if strings.HasPrefix(key, "95") && (len(key) == 5 || len(key) == 6) {
		return "service95"
	}
	if strings.HasPrefix(key, "1010") && len(key) == 8 {
		return "service1010"
	}
	if (strings.HasPrefix(key, "400") || strings.HasPrefix(key, "800")) && len(key) == 10 {
		return "service400"
	}
	if len(key) >= 3 && len(key) <= 6 {
		return "short"
	}
	return "unknown"
}

func containsAnyKeyword(text string, words []string) bool {
	for _, w := range words {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

func lookupOfflineGeo(shape, key string) *GeoInfo {
	dat := getPhoneDat()
	if dat != nil {
		switch shape {
		case "mobile":
			if g, ok := dat.LookupMobile(key); ok {
				return &g
			}
		case "landline":
			if g, ok := dat.LookupLandline(key); ok {
				return &g
			}
		}
	}
	if shape == "mobile" {
		if rule, ok := lookupMobileRule(key, key); ok {
			return &GeoInfo{
				Prefix:  key[:3],
				Carrier: rule.Carrier,
				Virtual: rule.Risk == "virtual",
			}
		}
	}
	if shape == "landline" {
		if region, ok := lookupDomesticAreaCode(key); ok {
			return &GeoInfo{
				City:    region,
				Carrier: "固话",
			}
		}
	}
	return nil
}

func decide(raw, key, shape string, geo *GeoInfo, yp *entry, online *OnlineInfo) Info {
	info := Info{
		Number: raw,
		Shape:  shape,
		Online: online,
	}

	// 1. 归属地与运营商：优先使用离线 phone.dat，其次在线 360/tmini 兜底。
	if geo != nil {
		info.Province = geo.Province
		info.City = geo.City
		info.Region = geo.Region()
		info.Zip = geo.Zip
		info.AreaCode = geo.AreaCode
		info.Carrier = geo.Carrier
		info.IsVirtual = geo.Virtual
	}
	if online != nil {
		if info.Region == "" && online.Area360 != nil {
			info.Province = online.Area360.Province
			info.City = online.Area360.City
			info.Region = formatRegion(online.Area360.Province, online.Area360.City)
			if info.Carrier == "" && online.Area360.SP != "" {
				info.Carrier = online.Area360.SP
			}
		}
		if info.Region == "" && online.Tmini != nil {
			info.Province = online.Tmini.Province
			info.City = online.Tmini.City
			info.Region = formatRegion(online.Tmini.Province, online.Tmini.City)
			if info.Carrier == "" && online.Tmini.CardType != "" {
				info.Carrier = online.Tmini.CardType
			}
		}
	}
	if info.IsVirtual {
		info.Risk = "virtual"
	}

	// 2. 最高可信度：黄页命中（metowolf/vCards）。
	if yp != nil {
		info.Name = yp.org
		info.Label = yp.label
		info.Category = yp.cat
		info.Source = "yellowpages"
		info.Logo = yp.logo
		info.AvatarURL = avatarURLFor(yp.logo)
		info.Reasons = []string{"黄页命中 " + yp.cat + "/" + yp.org}
		if strings.Contains(yp.cat, "快递") || strings.Contains(yp.cat, "外卖") {
			info.Risk = "courier"
			info.Verdict = "快递/外卖（平台官方号）"
		} else {
			info.Risk = "service"
			info.Verdict = "机构（" + yp.cat + "：" + yp.org + "）"
		}
		info.Tag = formatTag(info)
		return info
	}

	// 3. 在线众包标记（腾讯 / tmini）。
	var tags []string
	var reasons []string
	if online != nil {
		if online.TencentText != "" {
			tags = append(tags, online.TencentText)
		}
		if online.Tmini != nil && online.Tmini.Text != "" {
			tags = append(tags, online.Tmini.Text)
		}
		if online.TencentCode != nil {
			switch *online.TencentCode {
			case 2, 4:
				tags = append(tags, "营销")
			case 1:
				tags = append(tags, "机构")
			case 5:
				tags = append(tags, "商户认证")
			}
		}
	}
	info.CrowdTags = tags

	var courierTags, harassTags []string
	for _, t := range tags {
		if containsAnyKeyword(t, courierTagKeywords) {
			courierTags = append(courierTags, t)
		}
		if containsAnyKeyword(t, harassTagKeywords) {
			harassTags = append(harassTags, t)
		}
	}
	if len(courierTags) > 0 {
		reasons = append(reasons, "众包标记 "+strings.Join(courierTags, "/"))
	}
	if len(harassTags) > 0 {
		reasons = append(reasons, "众包标记 "+strings.Join(harassTags, "/"))
	}

	if len(courierTags) > 0 && len(harassTags) == 0 {
		info.Name = courierTags[0]
		info.Category = "快递/外卖"
		info.Risk = "courier"
		info.Source = "crowd"
		info.Verdict = "快递/外卖（众包标记）"
		info.Reasons = reasons
		info.Tag = formatTag(info)
		return info
	}
	if len(harassTags) > 0 {
		info.Name = harassTags[0]
		info.Category = "骚扰/营销"
		info.Risk = "harass"
		info.Source = "crowd"
		if len(courierTags) > 0 {
			info.Verdict = "骚扰/营销（与快递标记并存）"
		} else {
			info.Verdict = "骚扰/营销"
		}
		info.Reasons = reasons
		info.Tag = formatTag(info)
		return info
	}
	for _, t := range tags {
		if t == "机构" || t == "商户认证" || (online != nil && online.Tmini != nil && online.Tmini.Text == t && t != "") {
			info.Name = t
			if info.Name == "机构" && online != nil && online.TencentNote != "" {
				info.Name = online.TencentNote
			}
			info.Category = "机构认证"
			info.Risk = "service"
			info.Source = "crowd"
			if online != nil && online.TencentNote != "" && (t == "机构" || t == "商户认证") {
				info.Verdict = "机构（腾讯：" + online.TencentNote + "）"
			} else {
				info.Verdict = "机构（众包：" + info.Name + "）"
			}
			info.Reasons = append(reasons, "众包标记 "+info.Name)
			info.Tag = formatTag(info)
			return info
		}
	}

	// 4. 号码形态与本地规则兜底。
	if strings.HasPrefix(key, "95") && len(key) >= 8 {
		info.Name = "95外呼号段"
		info.Category = "疑似营销/催收"
		info.Risk = "telemarketing"
		info.Source = "rule"
		info.Verdict = "疑似营销/催收（95外呼长号）"
		info.Reasons = []string{"8位及以上95号段多为外呼营销或催收线路"}
		info.Tag = formatTag(info)
		return info
	}
	if strings.HasPrefix(key, "106") && len(key) >= 7 {
		info.Name = "106短信通道"
		info.Category = "短信服务号"
		info.Risk = "service"
		info.Source = "rule"
		info.Verdict = "短信服务号"
		info.Tag = formatTag(info)
		return info
	}

	switch shape {
	case "service95":
		info.Name = "95企业客服"
		info.Category = "企业客服"
		info.Risk = "service"
		info.Source = "rule"
		info.Verdict = "企业 95xxx 客服号（非黄页）"
		info.Reasons = []string{"95xxx 为工信部核配的全国统一客服号段"}
	case "service1010":
		info.Name = "1010企业总机"
		info.Category = "企业客服"
		info.Risk = "service"
		info.Source = "rule"
		info.Verdict = "企业 1010xxxx 总机号（非黄页）"
	case "service400":
		if strings.HasPrefix(key, "400") {
			info.Name = "400企业热线"
		} else {
			info.Name = "800免费热线"
		}
		info.Category = "企业客服"
		info.Risk = "service"
		info.Source = "rule"
		info.Verdict = "企业 400/800 号（非黄页）"
	case "short":
		info.Category = "短号/政务热线"
		info.Risk = "service"
		info.Source = "rule"
		info.Verdict = "短号/政务热线（非黄页）"
	case "mobile":
		if info.IsVirtual {
			info.Category = "虚拟号段(注意营销/骚扰风险)"
			info.Risk = "virtual"
			reasons = append(reasons, "虚拟运营商号段 → 常为隐私号（外卖/快递/网约车/中介外呼共用），不足以单独定性")
		} else if info.Carrier != "" {
			info.Category = "手机号码"
		}
		if online != nil && online.TencentCode != nil && *online.TencentCode == 0 {
			reasons = append(reasons, "腾讯：无标记")
		}
		if geo != nil && geo.Prefix != "" && len(geo.Prefix) == 7 {
			info.Source = "phonedat"
		} else if info.Carrier != "" {
			info.Source = "rule"
		}
		info.Verdict = "普通手机号（无标记）"
		info.Reasons = reasons
	case "landline":
		if info.Region != "" {
			info.Category = "固定电话"
			if getPhoneDat() != nil {
				info.Source = "phonedat"
			} else {
				info.Source = "rule"
			}
			info.Verdict = "固话（无标记）"
		}
	}

	info.Tag = formatTag(info)
	return info
}
