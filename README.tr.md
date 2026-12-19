[English](README.md)

# servertiming

[![CI](https://github.com/yilmazmurad/servertiming/actions/workflows/ci.yml/badge.svg)](https://github.com/yilmazmurad/servertiming/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/yilmazmurad/servertiming.svg)](https://pkg.go.dev/github.com/yilmazmurad/servertiming)
[![Go Version](https://img.shields.io/github/go-mod/go-version/yilmazmurad/servertiming)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

W3C [Server-Timing](https://www.w3.org/TR/server-timing/) ve `Timing-Allow-Origin`
HTTP başlıkları için sıfır bağımlılıklı bir Go kütüphanesi. Server-Timing, sunucunun
arka uç performans ölçümlerini (veritabanı süresi, önbellek isabetleri, toplam süre, …)
tarayıcıya göndermesini sağlar; tarayıcılar bunları DevTools'ta gösterir ve Resource
Timing API üzerinden erişilebilir kılar.

Go 1.23 veya üstünü gerektirir ve yalnızca standart kütüphaneyi kullanır.

## Özellikler

- 📐 **Spesifikasyona uygun serileştirici**: metrik adları için RFC 9110 token
  doğrulaması, temiz milisaniye ondalıkları (bilimsel gösterim yok, gereksiz sondaki
  sıfırlar atılır, negatif değerler 0'a sabitlenir), açıklamalar token veya kaçışlı
  quoted-string olarak yazılır.
- 🔍 **Eksiksiz ayrıştırıcı**: birden çok metrik, birden çok başlık satırı, büyük/küçük
  harf duyarsız `dur` ve `desc`, quoted-string kaçışlarının çözülmesi, bilinmeyen
  parametrelerin yok sayılması, boş liste elemanlarının tolere edilmesi.
- 🧵 **Context kaydedici ve span'ler**: `context.Context` içinde saklanan, eşzamanlı
  kullanıma güvenli `Recorder`; idempotent `Stop` içeren zamanlı `Span`lar,
  `Measure`/`MeasureErr` yardımcıları, isteğe bağlı metrik sınırı. Paket düzeyindeki
  yardımcılar context'te kaydedici yoksa hiçbir şey yapmaz.
- 🌐 **net/http middleware**: istek başına kaydedici, toplam handler süresi,
  `Timing-Allow-Origin`, istek başına `AllowFunc` denetimi, akışlı yanıtlar için HTTP
  trailer'ları, metrik sınırı. Sarmalanan `ResponseWriter` `Unwrap` metodunu
  uyguladığı için `http.ResponseController` çalışmaya devam eder.
- 🔁 **İstemci RoundTripper**: yukarı akış `Server-Timing` başlığını ayrıştırma,
  metrikleri (isteğe bağlı ön ekle) istek context'indeki kaydediciye aktarma, istemci
  tarafı gidiş-dönüş süresini kaydetme, geri çağırma (callback) desteği.
- 🪵 **log/slog**: `Metric` ve `*Recorder` türleri `slog.LogValuer` arayüzünü uygular.

## Kurulum

```sh
go get github.com/yilmazmurad/servertiming
```

## Kullanım

### Middleware

```go
mux := http.NewServeMux()
mux.HandleFunc("/users", func(w http.ResponseWriter, r *http.Request) {
    span := servertiming.Start(r.Context(), "db", "load users")
    users := loadUsers(r.Context())
    span.Stop()

    servertiming.MarkContext(r.Context(), "cache", "HIT")
    json.NewEncoder(w).Encode(users)
})

handler := servertiming.Middleware(
    servertiming.WithTotalMetric("total"),
    servertiming.WithTimingAllowOrigin("*"),
)(mux)

http.ListenAndServe(":8080", handler)
```

Yanıt başlığı:

```http
Server-Timing: db;dur=12.4;desc="load users", cache;desc=HIT, total;dur=13.1
Timing-Allow-Origin: *
```

Diğer seçenekler:

```go
servertiming.Middleware(
    // Zamanlamaları yalnızca debug isteklerine göster.
    servertiming.WithAllowFunc(func(r *http.Request) bool {
        return r.Header.Get("X-Debug") == "1"
    }),
    servertiming.WithMaxMetrics(20),
)
```

Trailer kullanılmadığında `WithTotalMetric`, toplam sürenin başlıklara
yazılabilmesi için yanıt gövdesini (en fazla 1 MiB veya handler flush edene kadar)
tamponlar.

### Span'ler ve elle kullanılan kaydediciler

```go
rec := servertiming.NewRecorder(servertiming.WithRecorderMaxMetrics(50))
ctx := servertiming.NewContext(r.Context(), rec)

span := servertiming.Start(ctx, "render")
render()
span.WithDescription("template") // yalnızca Stop'tan önce ayarlanırsa uygulanır
span.Stop()                      // idempotent

_ = rec.MeasureErr("save", "", func() error { return save() })

w.Header().Set("Server-Timing", rec.HeaderValue())
```

### Trailer ile akışlı yanıtlar

```go
handler := servertiming.Middleware(
    servertiming.WithTrailers(true),
    servertiming.WithTotalMetric("total"),
)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
    fmt.Fprintln(w, "part 1")
    http.NewResponseController(w).Flush() // başlıklar burada gönderilir

    span := servertiming.Start(r.Context(), "part2")
    fmt.Fprintln(w, "part 2")
    span.Stop() // Server-Timing trailer'ı olarak iletilir
}))
```

Başlıklar gönderilmeden önce kaydedilen metrikler `Server-Timing` başlığına,
sonradan kaydedilenler (`total` dahil) ise `Server-Timing` trailer'ına yazılır.
Trailer'lar chunked HTTP/1.1 ve HTTP/2 yanıtlarında iletilir.

### RoundTripper ile yukarı akış metriklerini aktarma

```go
client := &http.Client{
    Transport: &servertiming.Transport{
        ForwardToContext: true,   // yukarı akış metriklerini isteğin Recorder'ına kopyala
        Prefix:           "api_", // api_db;dur=...
        RecordRoundTrip:  "api_rtt",
        OnMetrics: func(req *http.Request, resp *http.Response, m []servertiming.Metric) {
            log.Printf("%s: %s", req.URL, servertiming.Format(m))
        },
    },
}
```

Middleware içindeki gelen isteğin context'i ile istemci çağrıldığında, yukarı akış
zamanlamaları kendi `Server-Timing` başlığınızda görünür.

### Ayrıştırma

```go
metrics, err := servertiming.Parse(`db;dur=53.2;desc="Main query", cache;desc=HIT`)
all, err := servertiming.ParseHeader(resp.Header) // tüm Server-Timing satırları
```

### slog ile loglama

```go
rec, _ := servertiming.FromContext(r.Context())
slog.Info("request timings", "timing", rec)
slog.Info("metric", "m", servertiming.NewMetric("db", 1500*time.Microsecond))
```

## İsimlendirme notu

Süresi olmayan metrik oluşturucu `Mark` adını taşır. Go'da aşırı yükleme (overloading)
olmadığı için, süresi olmayan bir metriği kaydeden paket düzeyindeki context
yardımcısı `MarkContext` olarak adlandırılmıştır. Kaydedici metodu `Recorder.Mark`tır.

## Test

```sh
gofmt -l .
go vet ./...
go test -race -cover ./...
```

## Lisans

[MIT](LICENSE) © 2026 Murat Yılmaz
