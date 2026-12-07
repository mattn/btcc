package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"log"
	"math"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mattn/go-sixel"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const name = "btcc"

const version = "0.0.1"

var revision = "HEAD"

// Point は時刻と価格の組
type Point struct {
	T time.Time
	V float64
}

func main() {
	var currency, period string
	var zero, logScale, showVersion bool
	flag.StringVar(&currency, "c", "USD", "表示通貨 (USD, JPY, EUR など)")
	flag.StringVar(&period, "d", "7d", "表示期間 (例: 30m, 6h, 1d, 2w, 3mo, 1y, all)")
	flag.BoolVar(&zero, "z", false, "縦軸の下限を 0 にする")
	flag.BoolVar(&logScale, "log", false, "縦軸を対数目盛りにする")
	flag.BoolVar(&showVersion, "v", false, "バージョンを表示する")
	flag.Parse()
	if showVersion {
		fmt.Printf("%s %s (rev: %s/%s)\n", name, version, revision, runtime.Version())
		return
	}
	currency = strings.ToUpper(currency)
	if zero && logScale {
		log.Fatal("-z と -log は同時に指定できません")
	}

	span, err := parsePeriod(period)
	if err != nil {
		log.Fatalf("期間の指定が不正です: %v", err)
	}

	// 1. ターミナルがSixelに対応しているか確認
	if !sixel.IsSupported() {
		log.Println("警告: このターミナルはSixelをサポートしていない可能性があります。")
	}

	// 2. BTC価格データの取得
	points, err := fetchBTCPrices(currency, span)
	if err != nil {
		log.Fatalf("価格データの取得に失敗: %v", err)
	}
	if len(points) < 2 {
		log.Fatalf("価格データが不足しています (%d 件)", len(points))
	}

	// 3. グラフ画像の生成 (幅800px, 高さ400px)
	img := drawChart(points, currency, zero, logScale, 800, 400)

	// 4. Sixel形式で標準出力へ描画
	fmt.Printf("BTC/%s %s Price Chart: %s\n", currency, period, formatPrice(points[len(points)-1].V, currency))
	enc := sixel.NewEncoder(os.Stdout)
	if err := enc.Encode(img); err != nil {
		log.Fatalf("Sixelエンコードエラー: %v", err)
	}
	fmt.Println()
}

// spanAll は全期間を表す
const spanAll time.Duration = 0

var periodRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*(m|min|mins|minutes?|h|hours?|d|days?|w|weeks?|mo|mon|months?|y|years?)$`)

// parsePeriod は "30m", "6h", "7d", "2w", "3mo", "1y" のような期間を解釈する
// (1mo = 30日, 1y = 365日)。"all" は全期間 (spanAll) を表す
func parsePeriod(s string) (time.Duration, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "all" {
		return spanAll, nil
	}
	m := periodRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("%q", s)
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, err
	}
	var unit time.Duration
	switch u := m[2]; {
	case u == "m" || strings.HasPrefix(u, "min"):
		unit = time.Minute
	case strings.HasPrefix(u, "h"):
		unit = time.Hour
	case strings.HasPrefix(u, "d"):
		unit = 24 * time.Hour
	case strings.HasPrefix(u, "w"):
		unit = 7 * 24 * time.Hour
	case strings.HasPrefix(u, "mo"):
		unit = 30 * 24 * time.Hour
	case strings.HasPrefix(u, "y"):
		unit = 365 * 24 * time.Hour
	}
	d := time.Duration(n * float64(unit))
	if d < 2*time.Minute {
		return 0, fmt.Errorf("%q は短すぎます (2分以上を指定してください)", s)
	}
	return d, nil
}

// Binance の klines で使える足の間隔
var intervals = []struct {
	name string
	d    time.Duration
}{
	{"1m", time.Minute},
	{"3m", 3 * time.Minute},
	{"5m", 5 * time.Minute},
	{"15m", 15 * time.Minute},
	{"30m", 30 * time.Minute},
	{"1h", time.Hour},
	{"2h", 2 * time.Hour},
	{"4h", 4 * time.Hour},
	{"6h", 6 * time.Hour},
	{"8h", 8 * time.Hour},
	{"12h", 12 * time.Hour},
	{"1d", 24 * time.Hour},
	{"3d", 3 * 24 * time.Hour},
	{"1w", 7 * 24 * time.Hour},
}

// Binance の klines は1回に最大1000本まで
const maxKlines = 1000

// fetchBTCPrices は指定期間の価格データを取得する。
// 通常は Binance を使い、全期間 (all) や Binance に無い古い期間は
// blockchain.com の日次データ (米ドル) を使う
func fetchBTCPrices(currency string, span time.Duration) ([]Point, error) {
	if span != spanAll {
		points, covered, err := fetchBinance(currency, span)
		if err != nil {
			return nil, err
		}
		if covered {
			return trimSpan(points, span), nil
		}
	}
	points, err := fetchHistorical(currency)
	if err != nil {
		return nil, err
	}
	if span != spanAll {
		points = trimSpan(points, span)
	}
	return points, nil
}

// trimSpan は最新から span より前のデータを除く
func trimSpan(points []Point, span time.Duration) []Point {
	if len(points) == 0 {
		return points
	}
	from := points[len(points)-1].T.Add(-span)
	i := sort.Search(len(points), func(i int) bool { return !points[i].T.Before(from) })
	if i > 0 {
		i-- // 左端が欠けないよう1本だけ残す
	}
	return points[i:]
}

func httpGetJSON(url string, v any) error {
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTPステータスエラー: %s (%s)", resp.Status, url)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// fetchBinance は Binance の klines API から価格データを取得する
// (../nostr-coinchart の fetchData と同じ取得方法)。
// 期間が1000本に収まる最も細かい足を選ぶ。
// covered は取得したデータが指定期間を満たしているかを表す
func fetchBinance(currency string, span time.Duration) (points []Point, covered bool, err error) {
	interval, limit := "", 0
	var ivd time.Duration
	for _, iv := range intervals {
		n := int(math.Ceil(float64(span) / float64(iv.d)))
		if n <= maxKlines {
			interval, limit, ivd = iv.name, n+1, iv.d
			break
		}
	}
	if interval == "" {
		return nil, false, nil // 1000本に収まらない
	}

	// Binance には BTCUSD が無いので USD は USDT で代用する
	quote := currency
	if quote == "USD" {
		quote = "USDT"
	}
	symbol := "BTC" + quote
	url := fmt.Sprintf("https://api.binance.com/api/v3/klines?symbol=%s&interval=%s&limit=%d", symbol, interval, limit)

	// [open_time, open, high, low, close, volume, close_time, ...]
	var data [][]any
	if err := httpGetJSON(url, &data); err != nil {
		return nil, false, err
	}

	now := time.Now()
	for _, d := range data {
		if len(d) < 7 {
			continue
		}
		ct, ok := d[6].(float64) // 終値の時刻 (ms)
		if !ok {
			return nil, false, fmt.Errorf("不正なデータ: %v", d[6])
		}
		s, ok := d[4].(string) // 終値
		if !ok {
			return nil, false, fmt.Errorf("不正なデータ: %v", d[4])
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, false, fmt.Errorf("不正なデータ: %w", err)
		}
		t := time.UnixMilli(int64(ct) + 1)
		if t.After(now) {
			t = now // 未確定の足は現在時刻とする
		}
		points = append(points, Point{T: t, V: v})
	}
	sort.Slice(points, func(i, j int) bool {
		return points[i].T.Before(points[j].T)
	})
	covered = len(points) >= 2 && !points[0].T.After(now.Add(-span+ivd))
	return points, covered, nil
}

// fetchHistorical は blockchain.com の Charts API から全期間の日次価格 (米ドル) を取得し、
// USD 以外は Frankfurter (欧州中央銀行の参照レート) の日次為替レートで換算する
func fetchHistorical(currency string) ([]Point, error) {
	var chart struct {
		Values []struct {
			X int64   `json:"x"` // UNIX 秒
			Y float64 `json:"y"` // 米ドル
		} `json:"values"`
	}
	if err := httpGetJSON("https://api.blockchain.info/charts/market-price?timespan=all&format=json&sampled=false", &chart); err != nil {
		return nil, err
	}

	var points []Point
	for _, v := range chart.Values {
		if v.Y <= 0 {
			continue // 2010年8月以前は価格が付いていない
		}
		points = append(points, Point{T: time.Unix(v.X, 0), V: v.Y})
	}
	sort.Slice(points, func(i, j int) bool {
		return points[i].T.Before(points[j].T)
	})
	if currency == "USD" || len(points) == 0 {
		return points, nil
	}

	// 日次為替レート (1 USD あたり)
	var fx struct {
		Rates map[string]map[string]float64 `json:"rates"`
	}
	start := points[0].T.UTC().AddDate(0, 0, -7).Format("2006-01-02")
	url := fmt.Sprintf("https://api.frankfurter.dev/v1/%s..?from=USD&to=%s", start, currency)
	if err := httpGetJSON(url, &fx); err != nil {
		return nil, fmt.Errorf("為替レートの取得に失敗 (%s は換算に対応していない可能性があります): %w", currency, err)
	}
	type rate struct {
		date string
		v    float64
	}
	var rates []rate
	for date, m := range fx.Rates {
		if v, ok := m[currency]; ok {
			rates = append(rates, rate{date, v})
		}
	}
	if len(rates) == 0 {
		return nil, fmt.Errorf("%s の為替レートがありません", currency)
	}
	sort.Slice(rates, func(i, j int) bool { return rates[i].date < rates[j].date })

	// 各日付について、その日以前で最も新しいレートで換算する (土日祝はレートが無い)
	for i := range points {
		date := points[i].T.UTC().Format("2006-01-02")
		j := sort.Search(len(rates), func(j int) bool { return rates[j].date > date })
		if j > 0 {
			j--
		}
		points[i].V *= rates[j].v
	}
	return points, nil
}

// 横軸の目盛り間隔の候補
var tickSteps = []struct {
	d      time.Duration
	months int // 月単位の目盛り (d は概算)
}{
	{5 * time.Minute, 0},
	{10 * time.Minute, 0},
	{15 * time.Minute, 0},
	{30 * time.Minute, 0},
	{time.Hour, 0},
	{2 * time.Hour, 0},
	{3 * time.Hour, 0},
	{6 * time.Hour, 0},
	{12 * time.Hour, 0},
	{24 * time.Hour, 0},
	{2 * 24 * time.Hour, 0},
	{7 * 24 * time.Hour, 0},
	{14 * 24 * time.Hour, 0},
	{30 * 24 * time.Hour, 1},
	{91 * 24 * time.Hour, 3},
	{182 * 24 * time.Hour, 6},
	{365 * 24 * time.Hour, 12},
	{2 * 365 * 24 * time.Hour, 24},
	{5 * 365 * 24 * time.Hour, 60},
}

// timeTicks は from から to の間の目盛り時刻とラベル書式を返す
func timeTicks(from, to time.Time, maxTicks int) ([]time.Time, string) {
	span := to.Sub(from)
	step := tickSteps[len(tickSteps)-1]
	for _, s := range tickSteps {
		if int(span/s.d) < maxTicks {
			step = s
			break
		}
	}

	format := "01/02"
	switch {
	case step.months >= 12:
		format = "2006"
	case step.months > 0:
		format = "2006/01"
	case step.d < 24*time.Hour && span <= 36*time.Hour:
		format = "15:04"
	case step.d < 24*time.Hour:
		format = "01/02 15h"
	}

	// 目盛りの起点を区切りの良い時刻にそろえる
	loc := from.Location()
	var t time.Time
	switch {
	case step.months > 0:
		t = time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, loc)
		if step.months >= 12 {
			t = time.Date(from.Year(), 1, 1, 0, 0, 0, 0, loc)
		} else {
			t = t.AddDate(0, -((int(t.Month()) - 1) % step.months), 0)
		}
	case step.d >= 24*time.Hour:
		t = time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	default:
		midnight := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
		t = midnight.Add(from.Sub(midnight) / step.d * step.d)
	}

	var ticks []time.Time
	for !t.After(to) {
		if !t.Before(from) {
			ticks = append(ticks, t)
		}
		if step.months > 0 {
			t = t.AddDate(0, step.months, 0)
		} else if step.d >= 24*time.Hour {
			t = t.AddDate(0, 0, int(step.d/(24*time.Hour)))
		} else {
			t = t.Add(step.d)
		}
	}
	return ticks, format
}

func drawChart(points []Point, currency string, zero, logScale bool, width, height int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, width, height))

	// 背景色 (ダークグレー)
	bgColor := color.RGBA{25, 28, 36, 255}
	draw.Draw(img, img.Bounds(), &image.Uniform{bgColor}, image.Point{}, draw.Src)

	if len(points) < 2 {
		return img
	}

	// 最小値・最大値の算出
	minP, maxP := points[0].V, points[0].V
	for _, p := range points {
		if p.V < minP {
			minP = p.V
		}
		if p.V > maxP {
			maxP = p.V
		}
	}
	if zero {
		minP = 0
	}
	if maxP == minP {
		if logScale {
			maxP, minP = maxP*1.1, minP/1.1
		} else {
			maxP, minP = maxP+1, minP-1
		}
	}

	// 縦軸の変換 (対数目盛りなら log10)
	tr := func(v float64) float64 { return v }
	if logScale {
		tr = math.Log10
	}
	lo, hi := tr(minP), tr(maxP)

	// 縦軸の目盛り
	var yTicks []float64
	if logScale {
		yTicks = logTicks(minP, maxP)
	} else {
		for i := 0; i <= 4; i++ {
			yTicks = append(yTicks, minP+(maxP-minP)*float64(i)/4)
		}
	}

	// 価格ラベルの最大幅に合わせて左余白を決める
	labelW := 0
	for _, v := range yTicks {
		if w := len(formatPrice(v, currency)); w > labelW {
			labelW = w
		}
	}
	padLeft, padRight, padTop, padBottom := labelW*7+20, 30, 30, 40
	plotW := float64(width - padLeft - padRight)
	plotH := float64(height - padTop - padBottom)

	from, to := points[0].T, points[len(points)-1].T
	xOf := func(t time.Time) int {
		return padLeft + int(float64(t.Sub(from))/float64(to.Sub(from))*plotW)
	}
	yOf := func(v float64) int {
		return padTop + int((1.0-(tr(v)-lo)/(hi-lo))*plotH)
	}

	// グリッド線と価格ラベルの描画
	gridColor := color.RGBA{55, 60, 75, 255}
	textColor := color.RGBA{200, 205, 215, 255}
	for _, v := range yTicks {
		y := yOf(v)
		drawLine(img, padLeft, y, width-padRight, y, gridColor)
		drawLabel(img, 10, y+4, formatPrice(v, currency), textColor)
	}

	// 縦グリッド線と時刻ラベルの描画
	ticks, format := timeTicks(from, to, 10)
	for _, t := range ticks {
		x := xOf(t)
		drawLine(img, x, padTop, x, height-padBottom, gridColor)
		label := t.Format(format)
		drawLabel(img, x-len(label)*7/2, height-padBottom+20, label, textColor)
	}

	// 折れ線グラフの描画 (ビットコインカラーのオレンジ)
	lineColor := color.RGBA{247, 147, 26, 255}
	for i := 0; i < len(points)-1; i++ {
		x1, y1 := xOf(points[i].T), yOf(points[i].V)
		x2, y2 := xOf(points[i+1].T), yOf(points[i+1].V)

		// 線を太く見せるため上下1pxずらして重ね描き
		drawLine(img, x1, y1, x2, y2, lineColor)
		drawLine(img, x1, y1+1, x2, y2+1, lineColor)
	}

	return img
}

// ブレゼンハムのアルゴリズムによる直線描画
func drawLine(img *image.RGBA, x0, y0, x1, y1 int, c color.Color) {
	dx := int(math.Abs(float64(x1 - x0)))
	dy := int(math.Abs(float64(y1 - y0)))
	sx, sy := -1, -1
	if x0 < x1 {
		sx = 1
	}
	if y0 < y1 {
		sy = 1
	}
	err := dx - dy

	for {
		img.Set(x0, y0, c)
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 > -dy {
			err -= dy
			x0 += sx
		}
		if e2 < dx {
			err += dx
			y0 += sy
		}
	}
}

// テキスト描画
func drawLabel(img *image.RGBA, x, y int, text string, c color.Color) {
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: basicfont.Face7x13,
		Dot:  fixed.Point26_6{X: fixed.I(x), Y: fixed.I(y)},
	}
	d.DrawString(text)
}

// logTicks は対数目盛りの目盛り値を返す。
// 10の累乗を基本とし、範囲が狭いときは 2, 5 倍も加える
func logTicks(minP, maxP float64) []float64 {
	lo, hi := math.Log10(minP), math.Log10(maxP)
	in := func(v float64) bool { return v >= minP*(1-1e-9) && v <= maxP*(1+1e-9) }

	var ticks []float64
	decades := int(math.Floor(hi)) - int(math.Ceil(lo)) + 1
	step := 1
	for decades/step > 8 {
		step++
	}
	for k := int(math.Ceil(lo)); k <= int(math.Floor(hi)); k += step {
		ticks = append(ticks, math.Pow(10, float64(k)))
	}
	if len(ticks) < 3 {
		ticks = ticks[:0]
		for k := int(math.Floor(lo)); k <= int(math.Ceil(hi)); k++ {
			for _, m := range []float64{1, 2, 5} {
				if v := m * math.Pow(10, float64(k)); in(v) {
					ticks = append(ticks, v)
				}
			}
		}
	}
	if len(ticks) < 3 {
		// それでも少なければ対数空間で等間隔に置く
		ticks = ticks[:0]
		for i := 0; i <= 4; i++ {
			ticks = append(ticks, math.Pow(10, lo+(hi-lo)*float64(i)/4))
		}
	}
	return ticks
}

// 価格を通貨に応じて桁区切り付きで整形する
// (basicfont は ASCII のみなので ¥ などの記号は使わず通貨コードを付ける)
// 100未満は有効数字3桁程度の小数で表す
func formatPrice(v float64, currency string) string {
	neg := v < 0
	v = math.Abs(v)
	var n string
	if v >= 100 || v == 0 {
		s := strconv.FormatInt(int64(math.Round(v)), 10)
		var b strings.Builder
		for i, r := range s {
			if i > 0 && (len(s)-i)%3 == 0 {
				b.WriteByte(',')
			}
			b.WriteRune(r)
		}
		n = b.String()
	} else {
		dec := 2 - int(math.Floor(math.Log10(v)))
		n = strconv.FormatFloat(v, 'f', dec, 64)
		n = strings.TrimRight(strings.TrimRight(n, "0"), ".")
	}
	if neg {
		n = "-" + n
	}
	if currency == "USD" {
		return "$" + n
	}
	return n + " " + currency
}
