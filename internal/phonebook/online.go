package phonebook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	tencentAuditReferer = "https://yun.m.qq.com/shouguan/audit/"
	onlineBrowserUA     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36"
	onlineCacheTTL      = 7 * 24 * time.Hour
	onlineCacheMaxItems = 2000
	defaultOnlineMs     = 3000
)

var (
	tencentBaseURL = "https://yun.m.qq.com"
	area360BaseURL = "https://cx.shouji.360.cn"
	tminiBaseURL   = "https://tmini.net"
)

var tencentCodeNotes = map[int]string{
	0: "无标记",
	1: "机构电话",
	2: "广告营销",
	4: "商业营销",
	5: "商户认证",
}

// Area360 描述 360 归属地接口返回的数据。
type Area360 struct {
	Province string `json:"province,omitempty"`
	City     string `json:"city,omitempty"`
	SP       string `json:"sp,omitempty"`
}

// TminiInfo 描述 tmini 聚合接口返回的众包细标签与归属地。
type TminiInfo struct {
	Text     string `json:"text,omitempty"`
	Province string `json:"province,omitempty"`
	City     string `json:"city,omitempty"`
	CardType string `json:"card_type,omitempty"`
}

// OnlineInfo 描述一次在线众包标记查询的结果。
type OnlineInfo struct {
	TencentCode *int       `json:"tencent_code,omitempty"`
	TencentNote string     `json:"tencent_note,omitempty"`
	TencentText string     `json:"tencent_text,omitempty"`
	Area360     *Area360   `json:"area360,omitempty"`
	Tmini       *TminiInfo `json:"tmini,omitempty"`
	CheckedAt   int64      `json:"checked_at,omitempty"`
}

type onlineCall struct {
	done       chan struct{}
	ready      chan struct{}
	readyOnce  sync.Once
	mu         sync.Mutex
	txMobile   []byte
	txLandline []byte
	areaRaw    []byte
	tminiRaw   []byte
	res        OnlineInfo
}

func newOnlineCall() *onlineCall {
	return &onlineCall{
		done:  make(chan struct{}),
		ready: make(chan struct{}),
	}
}

func (c *onlineCall) partialSnapshot() (OnlineInfo, bool) {
	c.mu.Lock()
	txMobile := c.txMobile
	txLandline := c.txLandline
	areaRaw := c.areaRaw
	tminiRaw := c.tminiRaw
	c.mu.Unlock()

	out := parseOnlineResponses(txMobile, txLandline, areaRaw, tminiRaw)
	if out.TencentCode != nil || out.TencentText != "" || out.Area360 != nil || out.Tmini != nil {
		return out, true
	}
	return OnlineInfo{}, false
}

func (c *onlineCall) markReadyIfTagged() {
	if c == nil {
		return
	}
	out, ok := c.partialSnapshot()
	if !ok {
		return
	}
	hasTag := out.TencentText != "" ||
		(out.TencentCode != nil && *out.TencentCode != 0) ||
		(out.Tmini != nil && out.Tmini.Text != "")
	if hasTag {
		c.readyOnce.Do(func() { close(c.ready) })
	}
}

var (
	onlinePolicyMu  sync.RWMutex
	onlineEnabled   = true
	onlineTimeoutMs = defaultOnlineMs

	onlineCacheMu sync.RWMutex
	onlineCache   = make(map[string]OnlineInfo)

	onlineInflightMu sync.Mutex
	onlineInflight   = make(map[string]*onlineCall)

	onlineHTTPTransport = &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   2 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   2 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	onlineHTTPClient = &http.Client{
		Transport: onlineHTTPTransport,
	}
)

// SetOnlinePolicy 设置在线众包查询开关与超时毫秒数。
func SetOnlinePolicy(enabled bool, timeoutMs int) {
	if timeoutMs <= 0 {
		timeoutMs = defaultOnlineMs
	}
	if timeoutMs < 1000 {
		timeoutMs = 1000
	}
	if timeoutMs > 10000 {
		timeoutMs = 10000
	}
	onlinePolicyMu.Lock()
	onlineEnabled = enabled
	onlineTimeoutMs = timeoutMs
	onlinePolicyMu.Unlock()
}

// OnlineEnabled 返回是否启用在线众包标记查询。
func OnlineEnabled() bool {
	onlinePolicyMu.RLock()
	defer onlinePolicyMu.RUnlock()
	return onlineEnabled
}

// OnlineTimeout 返回当前配置的在线众包查询超时。
func OnlineTimeout() time.Duration {
	onlinePolicyMu.RLock()
	defer onlinePolicyMu.RUnlock()
	return time.Duration(onlineTimeoutMs) * time.Millisecond
}

func getCachedOnline(key string) (OnlineInfo, bool) {
	if key == "" {
		return OnlineInfo{}, false
	}
	now := time.Now()
	onlineCacheMu.RLock()
	entry, ok := onlineCache[key]
	onlineCacheMu.RUnlock()
	if !ok {
		return OnlineInfo{}, false
	}
	if entry.CheckedAt <= 0 || now.Sub(time.Unix(entry.CheckedAt, 0)) > onlineCacheTTL {
		onlineCacheMu.Lock()
		delete(onlineCache, key)
		onlineCacheMu.Unlock()
		return OnlineInfo{}, false
	}
	return entry, true
}

func setCachedOnline(key string, info OnlineInfo) {
	if key == "" {
		return
	}
	if info.CheckedAt <= 0 {
		info.CheckedAt = time.Now().Unix()
	}
	onlineCacheMu.Lock()
	onlineCache[key] = info
	if len(onlineCache) > onlineCacheMaxItems {
		trimOnlineCacheLocked(onlineCacheMaxItems * 8 / 10)
	}
	snapshot := make(map[string]OnlineInfo, len(onlineCache))
	for k, v := range onlineCache {
		snapshot[k] = v
	}
	onlineCacheMu.Unlock()

	if dir := getDataDir(); dir != "" {
		saveOnlineCacheToDisk(dir, snapshot)
	}
}

func trimOnlineCacheLocked(targetSize int) {
	type kv struct {
		k  string
		ts int64
	}
	items := make([]kv, 0, len(onlineCache))
	now := time.Now()
	for k, v := range onlineCache {
		if v.CheckedAt <= 0 || now.Sub(time.Unix(v.CheckedAt, 0)) > onlineCacheTTL {
			delete(onlineCache, k)
			continue
		}
		items = append(items, kv{k: k, ts: v.CheckedAt})
	}
	if len(onlineCache) <= targetSize {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ts < items[j].ts })
	remove := len(onlineCache) - targetSize
	for i := 0; i < remove && i < len(items); i++ {
		delete(onlineCache, items[i].k)
	}
}

func onlineCacheCount() int {
	onlineCacheMu.RLock()
	defer onlineCacheMu.RUnlock()
	return len(onlineCache)
}

func loadOnlineCacheFromDisk(dir string) {
	if dir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, "online_cache.json"))
	if err != nil || len(raw) == 0 {
		return
	}
	var disk map[string]OnlineInfo
	if err := json.Unmarshal(raw, &disk); err != nil {
		return
	}
	now := time.Now()
	onlineCacheMu.Lock()
	for k, v := range disk {
		if v.CheckedAt > 0 && now.Sub(time.Unix(v.CheckedAt, 0)) <= onlineCacheTTL {
			onlineCache[k] = v
		}
	}
	onlineCacheMu.Unlock()
}

func saveOnlineCacheToDisk(dir string, snapshot map[string]OnlineInfo) {
	if dir == "" {
		return
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp := filepath.Join(dir, "online_cache.json.tmp")
	dst := filepath.Join(dir, "online_cache.json")
	if err := os.WriteFile(tmp, raw, 0o644); err == nil {
		_ = os.Rename(tmp, dst)
	}
}

func clearOnlineCacheMemory() {
	onlineCacheMu.Lock()
	onlineCache = make(map[string]OnlineInfo)
	onlineCacheMu.Unlock()
}

// LookupOnline 结合离线数据与腾讯/360/tmini 在线众包标记识别号码。
// 黄页或国际号码直接返回离线结果；未命中缓存时受 ctx 超时控制并发请求。
func LookupOnline(ctx context.Context, number string, forceRefresh bool) (Info, bool) {
	return lookupOnlineWithMode(ctx, number, forceRefresh, false)
}

// LookupOnlineFast 在来电通知/YakPhone 推送等低延迟场景下使用：
// 一旦任一众包源返回有效标记立即返回，不必等待慢源结束，同时后台仍会补全缓存。
func LookupOnlineFast(ctx context.Context, number string) (Info, bool) {
	return lookupOnlineWithMode(ctx, number, false, true)
}

func lookupOnlineWithMode(ctx context.Context, number string, forceRefresh, earlyOnTag bool) (Info, bool) {
	raw := strings.TrimSpace(number)
	if raw == "" {
		return Info{}, false
	}
	if intl, ok := lookupInternational(raw); ok {
		return intl, true
	}

	key := Key(raw)
	if key == "" {
		return Info{}, false
	}
	shape := classifyShape(key)
	yp, hasYP := getIndex().lookup(key)
	if hasYP {
		geo := lookupOfflineGeo(shape, key)
		return decide(raw, key, shape, geo, &yp, nil), true
	}

	geo := lookupOfflineGeo(shape, key)
	needArea360 := geo == nil || geo.Region() == ""

	var onlinePtr *OnlineInfo
	if !forceRefresh {
		if cached, ok := getCachedOnline(key); ok {
			onlinePtr = &cached
		}
	}
	if onlinePtr == nil && shape != "unknown" {
		if ctx == nil {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(context.Background(), OnlineTimeout())
			defer cancel()
		}
		if res, hasOnline := fetchOnlineDedup(ctx, key, shape, needArea360, forceRefresh, earlyOnTag); hasOnline {
			onlinePtr = &res
		}
	}

	info := decide(raw, key, shape, geo, nil, onlinePtr)
	if info.Tag == "" && info.Verdict == "" {
		return Info{}, false
	}
	return info, true
}

// WarmOnlineAsync 异步预热指定号码的在线众包缓存，不阻塞当前请求。
func WarmOnlineAsync(number string) {
	if !OnlineEnabled() {
		return
	}
	raw := strings.TrimSpace(number)
	if raw == "" {
		return
	}
	if _, isIntl := lookupInternational(raw); isIntl {
		return
	}
	key := Key(raw)
	if key == "" {
		return
	}
	shape := classifyShape(key)
	if shape == "unknown" {
		return
	}
	if _, hasYP := getIndex().lookup(key); hasYP {
		return
	}
	if _, cached := getCachedOnline(key); cached {
		return
	}
	onlineInflightMu.Lock()
	_, busy := onlineInflight[key]
	onlineInflightMu.Unlock()
	if busy {
		return
	}

	geo := lookupOfflineGeo(shape, key)
	needArea360 := geo == nil || geo.Region() == ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), OnlineTimeout())
		defer cancel()
		_, _ = fetchOnlineDedup(ctx, key, shape, needArea360, false, false)
	}()
}

func fetchOnlineDedup(ctx context.Context, key, shape string, needArea360, forceRefresh, earlyOnTag bool) (OnlineInfo, bool) {
	onlineInflightMu.Lock()
	var call *onlineCall
	if !forceRefresh {
		call = onlineInflight[key]
	}
	if call == nil {
		call = newOnlineCall()
		onlineInflight[key] = call
		onlineInflightMu.Unlock()

		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), OnlineTimeout())
			defer cancel()
			res := fetchOnline(bgCtx, key, shape, needArea360, call)
			call.res = res
			if res.CheckedAt > 0 {
				setCachedOnline(key, res)
			}
			close(call.done)

			onlineInflightMu.Lock()
			if onlineInflight[key] == call {
				delete(onlineInflight, key)
			}
			onlineInflightMu.Unlock()
		}()
	} else {
		onlineInflightMu.Unlock()
	}

	if earlyOnTag {
		select {
		case <-call.done:
			return call.res, call.res.CheckedAt > 0
		case <-call.ready:
			return call.partialSnapshot()
		case <-ctx.Done():
			return call.partialSnapshot()
		}
	}

	select {
	case <-call.done:
		return call.res, call.res.CheckedAt > 0
	case <-ctx.Done():
		return call.partialSnapshot()
	}
}

func fetchOnline(ctx context.Context, key, shape string, needArea360 bool, call *onlineCall) OnlineInfo {
	escaped := url.QueryEscape(key)
	client := onlineHTTPClient

	var (
		wg         sync.WaitGroup
		txMobile   []byte
		txLandline []byte
		areaRaw    []byte
		tminiRaw   []byte
	)

	tencentable := shape == "mobile" || shape == "service95" || shape == "service1010" || shape == "short"
	if tencentable {
		wg.Add(1)
		go func() {
			defer wg.Done()
			txMobile = httpGetOptional(ctx, client, strings.TrimRight(tencentBaseURL, "/")+"/core/sjg/moblie_phone_type?phone="+escaped+"&callback=cb", tencentAuditReferer)
			if call != nil && len(txMobile) > 0 {
				call.mu.Lock()
				call.txMobile = txMobile
				call.mu.Unlock()
				call.markReadyIfTagged()
			}
		}()
	}
	if shape == "landline" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			txLandline = httpGetOptional(ctx, client, strings.TrimRight(tencentBaseURL, "/")+"/core/sjg/phone_type_uncode?phone="+escaped+"&callback=cb", tencentAuditReferer)
			if call != nil && len(txLandline) > 0 {
				call.mu.Lock()
				call.txLandline = txLandline
				call.mu.Unlock()
				call.markReadyIfTagged()
			}
		}()
	}
	if needArea360 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			areaRaw = httpGetOptional(ctx, client, strings.TrimRight(area360BaseURL, "/")+"/phonearea.php?number="+escaped, "")
			if call != nil && len(areaRaw) > 0 {
				call.mu.Lock()
				call.areaRaw = areaRaw
				call.mu.Unlock()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		tminiRaw = httpGetOptional(ctx, client, strings.TrimRight(tminiBaseURL, "/")+"/api/PhoneInfo?phone="+escaped, "")
		if call != nil && len(tminiRaw) > 0 {
			call.mu.Lock()
			call.tminiRaw = tminiRaw
			call.mu.Unlock()
			call.markReadyIfTagged()
		}
	}()
	wg.Wait()

	out := parseOnlineResponses(txMobile, txLandline, areaRaw, tminiRaw)
	out.CheckedAt = time.Now().Unix()
	return out
}

func httpGetOptional(ctx context.Context, client *http.Client, targetURL, referer string) []byte {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", onlineBrowserUA)
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return nil
	}
	return body
}

func parseJSONP(raw []byte, dst any) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	if json.Unmarshal(trimmed, dst) == nil {
		return true
	}
	openIdx := bytes.IndexByte(trimmed, '(')
	closeIdx := bytes.LastIndexByte(trimmed, ')')
	if openIdx >= 0 && closeIdx > openIdx {
		return json.Unmarshal(trimmed[openIdx+1:closeIdx], dst) == nil
	}
	return false
}

func parseOnlineResponses(txMobile, txLandline, areaRaw, tminiRaw []byte) OnlineInfo {
	var out OnlineInfo

	if len(txMobile) > 0 {
		var payload struct {
			Data *int `json:"data"`
		}
		if parseJSONP(txMobile, &payload) && payload.Data != nil {
			code := *payload.Data
			out.TencentCode = &code
			if note, ok := tencentCodeNotes[code]; ok {
				out.TencentNote = note
			} else {
				out.TencentNote = "未知代码"
			}
		}
	}

	if len(txLandline) > 0 {
		var payload struct {
			ReCode *int   `json:"reCode"`
			Data   string `json:"data"`
		}
		if parseJSONP(txLandline, &payload) && payload.ReCode != nil && *payload.ReCode == 0 {
			if text := sanitizeOnlineText(payload.Data); text != "" {
				out.TencentText = text
			}
		}
	}

	if len(areaRaw) > 0 {
		var payload struct {
			Code int `json:"code"`
			Data struct {
				Province string `json:"province"`
				City     string `json:"city"`
				SP       string `json:"sp"`
			} `json:"data"`
		}
		if json.Unmarshal(bytes.TrimSpace(areaRaw), &payload) == nil && payload.Code == 0 {
			prov := sanitizeOnlineText(payload.Data.Province)
			city := sanitizeOnlineText(payload.Data.City)
			sp := sanitizeOnlineText(payload.Data.SP)
			if prov != "" || sp != "" {
				out.Area360 = &Area360{Province: prov, City: city, SP: sp}
			}
		}
	}

	if len(tminiRaw) > 0 {
		var payload struct {
			Code int `json:"code"`
			Data *struct {
				Text     string `json:"Text"`
				Province string `json:"Province"`
				City     string `json:"City"`
				CardType string `json:"CardType"`
			} `json:"data"`
		}
		if json.Unmarshal(bytes.TrimSpace(tminiRaw), &payload) == nil && payload.Code == 0 && payload.Data != nil {
			text := sanitizeOnlineText(payload.Data.Text)
			prov := sanitizeOnlineText(payload.Data.Province)
			city := sanitizeOnlineText(payload.Data.City)
			cardType := sanitizeOnlineText(payload.Data.CardType)
			if text != "" || prov != "" || city != "" || cardType != "" {
				out.Tmini = &TminiInfo{
					Text:     text,
					Province: prov,
					City:     city,
					CardType: cardType,
				}
			}
		}
	}

	return out
}

func sanitizeOnlineText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == 0x1b {
			if i+1 < len(runes) && runes[i+1] == '[' {
				i += 2
				for i < len(runes) && (runes[i] < '@' || runes[i] > '~') {
					i++
				}
				continue
			}
			i++
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if len([]rune(out)) > 64 {
		out = string([]rune(out)[:64])
	}
	return out
}
