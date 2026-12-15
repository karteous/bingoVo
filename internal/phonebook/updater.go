package phonebook

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	DefaultRepo          = "metowolf/vCards"
	DefaultIntervalHours = 168 // 7 days
	logoMaxSide          = 96
	phoneDatMaxAge       = 30 * 24 * time.Hour
)

var (
	githubAPIBase      = "https://api.github.com"
	githubCodeloadBase = "https://codeload.github.com"
	phoneDatDefaultURL = "https://raw.githubusercontent.com/pangongzi/phone/master/src/data/phone.dat"
)

// UpdateConfig 控制黄页、离线号段库与在线众包查询策略。
type UpdateConfig struct {
	AutoUpdate      bool   `json:"auto_update"`
	IntervalHours   int    `json:"interval_hours"`
	Repo            string `json:"repo"`
	MirrorURL       string `json:"mirror_url"`
	DatURL          string `json:"dat_url"`
	OnlineEnabled   bool   `json:"online_enabled"`
	OnlineTimeoutMs int    `json:"online_timeout_ms"`
}

// DefaultUpdateConfig 返回默认每周自动检查一次且开启众包识别的配置。
func DefaultUpdateConfig() UpdateConfig {
	return UpdateConfig{
		AutoUpdate:      true,
		IntervalHours:   DefaultIntervalHours,
		Repo:            DefaultRepo,
		DatURL:          phoneDatDefaultURL,
		OnlineEnabled:   true,
		OnlineTimeoutMs: defaultOnlineMs,
	}
}

// Normalize 规范化并补全默认配置。
func (c *UpdateConfig) Normalize() {
	if c.IntervalHours <= 0 {
		c.IntervalHours = DefaultIntervalHours
	}
	if c.IntervalHours < 1 {
		c.IntervalHours = 1
	}
	c.Repo = strings.TrimSpace(c.Repo)
	if c.Repo == "" {
		c.Repo = DefaultRepo
	}
	c.MirrorURL = strings.TrimRight(strings.TrimSpace(c.MirrorURL), "/")
	c.DatURL = strings.TrimSpace(c.DatURL)
	if c.DatURL == "" {
		c.DatURL = phoneDatDefaultURL
	}
	if c.OnlineTimeoutMs <= 0 {
		c.OnlineTimeoutMs = defaultOnlineMs
	}
	if c.OnlineTimeoutMs < 1000 {
		c.OnlineTimeoutMs = 1000
	}
	if c.OnlineTimeoutMs > 10000 {
		c.OnlineTimeoutMs = 10000
	}
}

// UpdateMeta 记录最近检查和更新的时间与错误信息。
type UpdateMeta struct {
	LastCheckedAt int64  `json:"last_checked_at"`
	LastUpdatedAt int64  `json:"last_updated_at"`
	LastError     string `json:"last_error,omitempty"`
}

// UpdateResult 描述一次检查或更新的执行结果。
type UpdateResult struct {
	Updated        bool   `json:"updated"`
	UpToDate       bool   `json:"up_to_date"`
	Revision       string `json:"revision"`
	Source         string `json:"source"`
	OrgCount       int    `json:"org_count"`
	NumberCount    int    `json:"number_count"`
	LogoCount      int    `json:"logo_count"`
	DatUpdated     bool   `json:"dat_updated"`
	DatVersion     string `json:"dat_version"`
	DatPrefixCount int    `json:"dat_prefix_count"`
}

// CheckAndUpdate 检查上游 metowolf/vCards 与 phone.dat 是否有更新，如有（或 force=true）则下载并热更新。
func CheckAndUpdate(ctx context.Context, cfg UpdateConfig, force bool) (UpdateResult, error) {
	cfg.Normalize()
	dir := getDataDir()
	if dir == "" {
		return UpdateResult{}, errors.New("phonebook data directory is not initialized")
	}

	client := &http.Client{Timeout: 45 * time.Second}
	fullSHA, shortSHA, err := fetchLatestRevision(ctx, client, cfg)
	if err != nil {
		return UpdateResult{}, err
	}

	vcardsUpdated := false
	cur := CurrentStatus()
	if force || cur.Revision == "" || !strings.EqualFold(cur.Revision, shortSHA) {
		tarURL := fmt.Sprintf("%s/%s/tar.gz/%s", githubCodeloadBase, cfg.Repo, fullSHA)
		if cfg.MirrorURL != "" {
			tarURL = cfg.MirrorURL + "/" + tarURL
		}
		rawJSON, logos, err := downloadAndBuild(ctx, client, tarURL, cfg.Repo, shortSHA)
		if err != nil {
			return UpdateResult{}, err
		}
		if err := persistAndReload(dir, rawJSON, logos); err != nil {
			return UpdateResult{}, err
		}
		vcardsUpdated = true
	}

	datUpdated, datErr := UpdatePhoneDat(ctx, cfg, force)
	next := CurrentStatus()
	res := UpdateResult{
		Updated:        vcardsUpdated || datUpdated,
		UpToDate:       !vcardsUpdated && !datUpdated,
		Revision:       next.Revision,
		Source:         next.Source,
		OrgCount:       next.OrgCount,
		NumberCount:    next.NumberCount,
		LogoCount:      next.LogoCount,
		DatUpdated:     datUpdated,
		DatVersion:     next.DatVersion,
		DatPrefixCount: next.DatPrefixCount,
	}
	if datErr != nil {
		return res, datErr
	}
	return res, nil
}

// UpdatePhoneDat 检查并下载更新离线 7 位号段库 phone.dat（支持 MirrorURL 加速）。
func UpdatePhoneDat(ctx context.Context, cfg UpdateConfig, force bool) (bool, error) {
	cfg.Normalize()
	dir := getDataDir()
	if dir == "" {
		return false, errors.New("phonebook data directory is not initialized")
	}
	dst := filepath.Join(dir, "phone.dat")
	if !force && CurrentStatus().DatLoaded {
		if st, err := os.Stat(dst); err == nil && time.Since(st.ModTime()) < phoneDatMaxAge {
			return false, nil
		}
	}

	targetURL := cfg.DatURL
	if cfg.MirrorURL != "" && (strings.HasPrefix(targetURL, "https://github.com/") || strings.HasPrefix(targetURL, "https://raw.githubusercontent.com/")) {
		targetURL = cfg.MirrorURL + "/" + targetURL
	}

	client := &http.Client{Timeout: 90 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", "bingoVo-phonebook-updater")

	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Errorf("下载 phone.dat 失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Errorf("下载 phone.dat 返回 HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return false, fmt.Errorf("读取 phone.dat 失败：%w", err)
	}
	dat, err := ParsePhoneDat(raw)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return false, err
	}
	SetPhoneDat(dat)
	return true, nil
}

func fetchLatestRevision(ctx context.Context, client *http.Client, cfg UpdateConfig) (string, string, error) {
	apiURL := fmt.Sprintf("%s/repos/%s/commits?per_page=1", githubAPIBase, cfg.Repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "bingoVo-phonebook-updater")

	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("检查黄页版本失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", "", fmt.Errorf("检查黄页版本返回 HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var commits []struct {
		SHA string `json:"sha"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&commits); err != nil {
		return "", "", fmt.Errorf("解析版本信息失败：%w", err)
	}
	if len(commits) == 0 {
		return "", "", errors.New("上游未返回任何提交记录")
	}
	sha := strings.TrimSpace(commits[0].SHA)
	if len(sha) < 7 {
		return "", "", errors.New("上游返回了无效的提交哈希")
	}
	return sha, sha[:7], nil
}

func downloadAndBuild(ctx context.Context, client *http.Client, tarURL, repo, rev string) ([]byte, map[string][]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tarURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "bingoVo-phonebook-updater")

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("下载黄页压缩包失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, fmt.Errorf("下载黄页压缩包返回 HTTP %d", resp.StatusCode)
	}

	gz, err := gzip.NewReader(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, nil, fmt.Errorf("解压黄页 gzip 失败：%w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	yamls := make(map[string][]byte) // key: "<category>/<base>"
	pngs := make(map[string][]byte)  // key: "<category>/<base>"

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("读取黄页 tar 失败：%w", err)
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size <= 0 || hdr.Size > 2<<20 {
			continue
		}
		cat, base, ext, ok := splitVCardAssetPath(hdr.Name)
		if !ok {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, 2<<20))
		if err != nil {
			return nil, nil, err
		}
		key := cat + "/" + base
		if ext == ".yaml" {
			yamls[key] = data
		} else if ext == ".png" {
			pngs[key] = data
		}
	}

	if len(yamls) == 0 {
		return nil, nil, errors.New("压缩包中未找到 data/*/*.yaml 黄页数据")
	}

	var orgs []yellowpagesOrg
	logos := make(map[string][]byte)
	for key, yData := range yamls {
		cat, _, _ := strings.Cut(key, "/")
		org, err := parseVCardYAML(cat, yData)
		if err != nil {
			continue
		}
		if org.Numbers == nil {
			org.Numbers = []yellowpagesNumber{}
		}
		if pData, ok := pngs[key]; ok {
			if shrunk, err := shrinkPNG(pData, logoMaxSide); err == nil {
				sum := sha256.Sum256(shrunk)
				logoName := hex.EncodeToString(sum[:8]) + ".png"
				org.Logo = logoName
				logos[logoName] = shrunk
			}
		}
		orgs = append(orgs, org)
	}
	if len(orgs) == 0 {
		return nil, nil, errors.New("未能解析出有效的黄页机构数据")
	}

	sort.Slice(orgs, func(i, j int) bool {
		if orgs[i].Category != orgs[j].Category {
			return orgs[i].Category < orgs[j].Category
		}
		return orgs[i].Name < orgs[j].Name
	})

	source := "https://github.com/" + repo + "@" + rev
	rawJSON, err := json.MarshalIndent(yellowpagesFile{
		Source: source,
		Orgs:   orgs,
	}, "", " ")
	if err != nil {
		return nil, nil, err
	}
	return append(rawJSON, '\n'), logos, nil
}

func splitVCardAssetPath(name string) (category, base, ext string, ok bool) {
	norm := strings.TrimPrefix(filepath.ToSlash(name), "./")
	idx := strings.Index(norm, "/data/")
	var rel string
	if idx >= 0 {
		rel = norm[idx+len("/data/"):]
	} else if strings.HasPrefix(norm, "data/") {
		rel = strings.TrimPrefix(norm, "data/")
	} else {
		return "", "", "", false
	}
	parts := strings.Split(rel, "/")
	if len(parts) != 2 {
		return "", "", "", false
	}
	ext = strings.ToLower(filepath.Ext(parts[1]))
	if ext != ".yaml" && ext != ".png" {
		return "", "", "", false
	}
	base = strings.TrimSuffix(parts[1], filepath.Ext(parts[1]))
	if parts[0] == "" || base == "" {
		return "", "", "", false
	}
	return parts[0], base, ext, true
}

func parseVCardYAML(category string, data []byte) (yellowpagesOrg, error) {
	o := yellowpagesOrg{Category: category}
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := sc.Text()
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		switch {
		case indent == 2:
			key, value, _ := strings.Cut(text, ":")
			section = key
			if key == "organization" {
				o.Name = unquoteYAML(value)
			}
		case section != "cellPhone":
		case strings.HasPrefix(text, "- "):
			item := strings.TrimPrefix(text, "- ")
			if v, ok := strings.CutPrefix(item, "number:"); ok {
				item = v
			}
			if num := unquoteYAML(item); num != "" {
				o.Numbers = append(o.Numbers, yellowpagesNumber{Number: num})
			}
		case strings.HasPrefix(text, "label:") && len(o.Numbers) > 0:
			o.Numbers[len(o.Numbers)-1].Label = unquoteYAML(strings.TrimPrefix(text, "label:"))
		}
	}
	if o.Name == "" {
		return o, errors.New("missing organization")
	}
	return o, sc.Err()
}

func unquoteYAML(s string) string {
	return strings.Trim(strings.TrimSpace(s), `"'`)
}

func shrinkPNG(raw []byte, size int) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, errors.New("empty png")
	}
	var outImg image.Image = img
	if w > size || h > size {
		dw, dh := size, max(1, h*size/w)
		if h > w {
			dw, dh = max(1, w*size/h), size
		}
		dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
		for y := 0; y < dh; y++ {
			y0, y1 := b.Min.Y+y*h/dh, b.Min.Y+(y+1)*h/dh
			if y1 <= y0 {
				y1 = y0 + 1
			}
			for x := 0; x < dw; x++ {
				x0, x1 := b.Min.X+x*w/dw, b.Min.X+(x+1)*w/dw
				if x1 <= x0 {
					x1 = x0 + 1
				}
				var r, g, bl, a, n uint64
				for sy := y0; sy < y1; sy++ {
					for sx := x0; sx < x1; sx++ {
						cr, cg, cb, ca := img.At(sx, sy).RGBA()
						r, g, bl, a, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca), n+1
					}
				}
				dst.Set(x, y, color.RGBA64{uint16(r / n), uint16(g / n), uint16(bl / n), uint16(a / n)})
			}
		}
		outImg = dst
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, outImg); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func persistAndReload(dir string, rawJSON []byte, logos map[string][]byte) error {
	logosDir := filepath.Join(dir, "logos")
	if err := os.MkdirAll(logosDir, 0o755); err != nil {
		return err
	}
	for name, data := range logos {
		if !validLogoName.MatchString(name) {
			continue
		}
		dst := filepath.Join(logosDir, name)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		_ = os.WriteFile(dst, data, 0o644)
	}
	tmpJSON := filepath.Join(dir, "yellowpages.json.tmp")
	finalJSON := filepath.Join(dir, "yellowpages.json")
	if err := os.WriteFile(tmpJSON, rawJSON, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpJSON, finalJSON); err != nil {
		return err
	}
	idx := buildIndex(rawJSON, true)
	if idx.orgCount == 0 {
		return errors.New("reloaded yellowpages index is empty")
	}
	setActiveIndex(idx)
	return nil
}
