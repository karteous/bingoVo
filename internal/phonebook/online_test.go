package phonebook

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOnlineCrowdAggregationAndPrecedence(t *testing.T) {
	prevTx := tencentBaseURL
	prev360 := area360BaseURL
	prevTmini := tminiBaseURL
	prevDir := getDataDir()
	prevDat := getPhoneDat()
	defer func() {
		tencentBaseURL = prevTx
		area360BaseURL = prev360
		tminiBaseURL = prevTmini
		stateMu.Lock()
		activeDat = prevDat
		stateMu.Unlock()
		clearOnlineCacheMemory()
		Init(prevDir)
	}()

	clearOnlineCacheMemory()
	tmpDir := t.TempDir()
	Init(tmpDir)

	// 合成一个最小 phone.dat，验证归属地与众包结合。
	rawDat := buildSyntheticPhoneDat("2502", []syntheticDatRow{
		{prefix: 1651234, province: "北京", city: "北京", zip: "100000", areaCode: "010", cardType: 6},
		{prefix: 1380013, province: "上海", city: "上海", zip: "200000", areaCode: "021", cardType: 1},
	})
	dat, err := ParsePhoneDat(rawDat)
	if err != nil {
		t.Fatal(err)
	}
	SetPhoneDat(dat)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		phone := r.URL.Query().Get("phone")
		if phone == "" {
			phone = r.URL.Query().Get("number")
		}
		switch r.URL.Path {
		case "/core/sjg/moblie_phone_type":
			if phone == "13800138000" {
				_, _ = w.Write([]byte(`cb({"data":2,"reCode":0})`))
			} else {
				_, _ = w.Write([]byte(`cb({"data":0,"reCode":0})`))
			}
		case "/core/sjg/phone_type_uncode":
			_, _ = w.Write([]byte(`cb({"data":"商业营销","reCode":0})`))
		case "/phonearea.php":
			_, _ = w.Write([]byte(`{"code":0,"data":{"province":"北京","city":"","sp":"移动"}}`))
		case "/api/PhoneInfo":
			switch phone {
			case "16512345678":
				// 含 ANSI 转义与控制字符，验证清洗逻辑
				_, _ = w.Write([]byte(`{"code":0,"data":{"Text":"\u001b[31m美团外卖配送\u001b[0m","Province":"北京","City":"北京","CardType":"移动虚拟"}}`))
			case "13800138000":
				// tmini 返回限流 ckey 错误码，应优雅忽略但保留腾讯营销标记
				_, _ = w.Write([]byte(`{"code":215,"msg":"ckey required"}`))
			default:
				_, _ = w.Write([]byte(`{"code":0,"data":{"Text":""}}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tencentBaseURL = srv.URL
	area360BaseURL = srv.URL
	tminiBaseURL = srv.URL

	// 1. 快递/外卖众包标记优先判定
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	info, ok := LookupOnline(ctx, "16512345678", false)
	if !ok {
		t.Fatal("expected 16512345678 to match")
	}
	if info.Risk != "courier" || info.Source != "crowd" || info.Name != "美团外卖配送" {
		t.Fatalf("expected courier crowd verdict, got %+v", info)
	}
	if info.Region != "北京" || !info.IsVirtual {
		t.Fatalf("expected phone.dat geo merged, got %+v", info)
	}

	// 2. 缓存命中不应再触发 HTTP 请求
	before := hits.Load()
	infoCached, ok := Lookup("16512345678")
	if !ok || infoCached.Risk != "courier" {
		t.Fatalf("expected Lookup to hit online cache, got %+v", infoCached)
	}
	if hits.Load() != before {
		t.Fatalf("expected offline Lookup not to hit network")
	}

	// 3. 骚扰/营销众包标记判定
	infoHarass, ok := LookupOnline(ctx, "13800138000", false)
	if !ok || infoHarass.Risk != "harass" || infoHarass.Verdict != "骚扰/营销" {
		t.Fatalf("expected harass verdict for 13800138000, got %+v", infoHarass)
	}

	// 4. 黄页命中优先级高于众包且不请求外网
	beforeYP := hits.Load()
	infoYP, ok := LookupOnline(ctx, "95338", false)
	if !ok || infoYP.Source != "yellowpages" || infoYP.Risk != "courier" {
		t.Fatalf("expected yellowpages courier for 95338, got %+v", infoYP)
	}
	if hits.Load() != beforeYP {
		t.Fatalf("expected yellowpages lookup to skip network")
	}

	// 5. 持久化缓存落盘验证
	if _, err := os.Stat(filepath.Join(tmpDir, "online_cache.json")); err != nil {
		t.Fatalf("expected online_cache.json on disk: %v", err)
	}
}

func TestLookupOnlineReturnsPartialResultWhenSlowSourceTimesOut(t *testing.T) {
	prevTx := tencentBaseURL
	prev360 := area360BaseURL
	prevTmini := tminiBaseURL
	prevDir := getDataDir()
	defer func() {
		tencentBaseURL = prevTx
		area360BaseURL = prev360
		tminiBaseURL = prevTmini
		clearOnlineCacheMemory()
		Init(prevDir)
	}()

	clearOnlineCacheMemory()
	Init(t.TempDir())

	var areaHits atomic.Int32
	txDone := make(chan struct{}, 1)
	releaseTmini := make(chan struct{})
	var closeOnce sync.Once
	closeRelease := func() { closeOnce.Do(func() { close(releaseTmini) }) }
	tminiDone := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/core/sjg/phone_type_uncode":
			_, _ = w.Write([]byte(`cb({"data":"高风险电话","reCode":0})`))
			select {
			case txDone <- struct{}{}:
			default:
			}
		case "/phonearea.php":
			areaHits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"data":{"province":"上海","city":"上海","sp":"固话"}}`))
		case "/api/PhoneInfo":
			<-releaseTmini
			_, _ = w.Write([]byte(`{"code":0,"data":{"Text":"高风险电话","Province":"上海","City":"上海"}}`))
			select {
			case tminiDone <- struct{}{}:
			default:
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer closeRelease()

	tencentBaseURL = srv.URL
	area360BaseURL = srv.URL
	tminiBaseURL = srv.URL

	WarmOnlineAsync("02120381436")
	select {
	case <-txDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fast tencent response")
	}

	// 慢源尚未返回时，短超时必须立即拿到腾讯已返回的众包标记，而不是退回只剩归属地。
	lookupCtx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	info, ok := LookupOnline(lookupCtx, "02120381436", false)
	if !ok {
		t.Fatal("expected partial online lookup to succeed")
	}
	if info.Risk != "harass" || info.Name != "高风险电话" {
		t.Fatalf("partial lookup = %+v, want Risk=harass Name=高风险电话", info)
	}
	if areaHits.Load() != 0 {
		t.Fatalf("area360 hits = %d, want 0 when offline landline region exists", areaHits.Load())
	}

	closeRelease()
	select {
	case <-tminiDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tmini goroutine")
	}

	// 后台完成后缓存应就绪，离线 Lookup 也能命中。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cached, ok := Lookup("02120381436"); ok && cached.Source == "crowd" && cached.Name == "高风险电话" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected completed online result to populate cache")
}

func TestLookupOnlineFastReturnsImmediatelyOnFirstTag(t *testing.T) {
	prevTx := tencentBaseURL
	prev360 := area360BaseURL
	prevTmini := tminiBaseURL
	prevDir := getDataDir()
	defer func() {
		tencentBaseURL = prevTx
		area360BaseURL = prev360
		tminiBaseURL = prevTmini
		clearOnlineCacheMemory()
		Init(prevDir)
	}()

	clearOnlineCacheMemory()
	Init(t.TempDir())

	releaseTmini := make(chan struct{})
	var closeOnce sync.Once
	closeRelease := func() { closeOnce.Do(func() { close(releaseTmini) }) }
	tminiDone := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/core/sjg/phone_type_uncode":
			_, _ = w.Write([]byte(`cb({"data":"骚扰电话","reCode":0})`))
		case "/api/PhoneInfo":
			<-releaseTmini
			_, _ = w.Write([]byte(`{"code":0,"data":{"Text":""}}`))
			select {
			case tminiDone <- struct{}{}:
			default:
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer closeRelease()

	tencentBaseURL = srv.URL
	area360BaseURL = srv.URL
	tminiBaseURL = srv.URL

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	info, ok := LookupOnlineFast(ctx, "02131782124")
	elapsed := time.Since(start)
	if !ok || info.Risk != "harass" || info.Name != "骚扰电话" {
		t.Fatalf("LookupOnlineFast = (%+v, %v), want harass/骚扰电话", info, ok)
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("LookupOnlineFast took %v, expected immediate early return before slow source", elapsed)
	}

	closeRelease()
	select {
	case <-tminiDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background tmini request")
	}
}

func TestLookupOnlineFastWaitsWhenFastSourceHasNoTag(t *testing.T) {
	prevTx := tencentBaseURL
	prev360 := area360BaseURL
	prevTmini := tminiBaseURL
	prevDir := getDataDir()
	prevDat := getPhoneDat()
	defer func() {
		tencentBaseURL = prevTx
		area360BaseURL = prev360
		tminiBaseURL = prevTmini
		stateMu.Lock()
		activeDat = prevDat
		stateMu.Unlock()
		clearOnlineCacheMemory()
		Init(prevDir)
	}()

	clearOnlineCacheMemory()
	Init(t.TempDir())
	rawDat := buildSyntheticPhoneDat("2502", []syntheticDatRow{
		{prefix: 1390000, province: "北京", city: "北京", zip: "100000", areaCode: "010", cardType: 1},
	})
	dat, err := ParsePhoneDat(rawDat)
	if err != nil {
		t.Fatal(err)
	}
	SetPhoneDat(dat)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/core/sjg/moblie_phone_type":
			_, _ = w.Write([]byte(`cb({"data":0,"reCode":0})`))
		case "/api/PhoneInfo":
			time.Sleep(80 * time.Millisecond)
			_, _ = w.Write([]byte(`{"code":0,"data":{"Text":"顺丰快递"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tencentBaseURL = srv.URL
	area360BaseURL = srv.URL
	tminiBaseURL = srv.URL

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	info, ok := LookupOnlineFast(ctx, "13900001234")
	if !ok || info.Risk != "courier" || info.Name != "顺丰快递" {
		t.Fatalf("LookupOnlineFast = (%+v, %v), want courier/顺丰快递", info, ok)
	}
}
