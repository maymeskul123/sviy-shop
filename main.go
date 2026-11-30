package main

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"html/template"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Product struct {
	ID          int
	ExternalID  string
	Title       string
	Slug        string
	Category    string
	Description string
	PriceUAH    int
	ImageURL    string
}

type YMLCatalog struct {
	Shop struct {
		Categories []struct {
			ID   string `xml:"id,attr"`
			Name string `xml:",chardata"`
		} `xml:"categories>category"`
		Offers []struct {
			ID          string   `xml:"id,attr"`
			Available   string   `xml:"available,attr"`
			Price       float64  `xml:"price"`
			OldPrice    float64  `xml:"oldprice"`
			CategoryID  string   `xml:"categoryId"`
			Pictures    []string `xml:"picture"`
			Name        string   `xml:"name"`
			NameUA      string   `xml:"name_ua"`
			Description string   `xml:"description"`
			DescUA      string   `xml:"description_ua"`
		} `xml:"offers>offer"`
	} `xml:"shop"`
}

var db *pgxpool.Pool

func main() {
	ctx := context.Background()
	var err error
	db, err = pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("DB connection error: %v", err)
	}
	defer db.Close()

	go startFeedSyncWorker()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	})
	mux.HandleFunc("GET /", handleHome)
	mux.HandleFunc("GET /product/{slug}", handleProductPage)
	mux.HandleFunc("GET /sitemap.xml", handleSitemap)
	mux.HandleFunc("GET /robots.txt", handleRobots)
	mux.HandleFunc("POST /order", handleOrder)
	mux.HandleFunc("GET /admin/sync", handleManualSync)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Printf("SVIY Shop started on :%s", port)
	log.Fatal(http.ListenAndServe(":"+port, mux))
}

func startFeedSyncWorker() {
	feedURL := os.Getenv("FEED_URL")
	if feedURL == "" {
		log.Println("FEED_URL not set, skipping XML sync")
		return
	}
	time.Sleep(5 * time.Second)
	if count, err := syncXMLFeed(context.Background(), feedURL); err != nil {
		log.Printf("Initial XML sync error: %v", err)
	} else {
		log.Printf("Initial XML sync complete: %d products processed", count)
	}

	ticker := time.NewTicker(6 * time.Hour)
	for range ticker.C {
		if count, err := syncXMLFeed(context.Background(), feedURL); err != nil {
			log.Printf("Scheduled XML sync error: %v", err)
		} else {
			log.Printf("Scheduled XML sync complete: %d products processed", count)
		}
	}
}

func handleManualSync(w http.ResponseWriter, r *http.Request) {
	adminKey := os.Getenv("ADMIN_KEY")
	if adminKey == "" || r.URL.Query().Get("key") != adminKey {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	feedURL := os.Getenv("FEED_URL")
	if feedURL == "" {
		http.Error(w, "FEED_URL is empty", http.StatusBadRequest)
		return
	}
	count, err := syncXMLFeed(r.Context(), feedURL)
	if err != nil {
		http.Error(w, fmt.Sprintf("Sync failed: %v", err), http.StatusInternalServerError)
		return
	}
	fmt.Fprintf(w, "OK! Synced %d products from feed.", count)
}

func syncXMLFeed(ctx context.Context, feedURL string) (int, error) {
	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Get(feedURL)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}

	var catalog YMLCatalog
	if err := xml.Unmarshal(body, &catalog); err != nil {
		return 0, err
	}

	catMap := make(map[string]string)
	for _, c := range catalog.Shop.Categories {
		catMap[c.ID] = strings.TrimSpace(c.Name)
	}

	markup := 50.0
	if mStr := os.Getenv("MARKUP_PERCENT"); mStr != "" {
		if mVal, err := strconv.ParseFloat(mStr, 64); err == nil && mVal >= 0 {
			markup = mVal
		}
	}

	processed := 0
	for _, offer := range catalog.Shop.Offers {
		if offer.ID == "" || offer.Price <= 0 {
			continue
		}
		title := strings.TrimSpace(offer.NameUA)
		if title == "" {
			title = strings.TrimSpace(offer.Name)
		}
		if title == "" {
			continue
		}

		rawDesc := strings.TrimSpace(offer.DescUA)
		if rawDesc == "" {
			rawDesc = strings.TrimSpace(offer.Description)
		}
		cleanDesc := cleanHTMLText(rawDesc)
		if len([]rune(cleanDesc)) > 260 {
			cleanDesc = string([]rune(cleanDesc)[:257]) + "..."
		}

		category := catMap[offer.CategoryID]
		if category == "" {
			category = "Зоотовари"
		}

		imgURL := "https://placehold.co"
		if len(offer.Pictures) > 0 && strings.TrimSpace(offer.Pictures[0]) != "" {
			imgURL = strings.TrimSpace(offer.Pictures[0])
		}

		retailFloat := offer.Price * (1.0 + markup/100.0)
		retailPrice := int(math.Ceil(retailFloat/5.0) * 5)

		inStock := strings.ToLower(offer.Available) != "false"
		slug := makeSlug(title, offer.ID)

		_, err := db.Exec(ctx, `
			INSERT INTO products (external_id, title, slug, category, description, price_uah, image_url, in_stock)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (external_id) DO UPDATE SET
				title = EXCLUDED.title,
				category = EXCLUDED.category,
				description = EXCLUDED.description,
				price_uah = EXCLUDED.price_uah,
				image_url = EXCLUDED.image_url,
				in_stock = EXCLUDED.in_stock
		`, offer.ID, title, slug, category, cleanDesc, retailPrice, imgURL, inStock)
		if err == nil {
			processed++
		}
	}

	if processed > 0 {
		_, _ = db.Exec(ctx, `UPDATE products SET in_stock = FALSE WHERE external_id IN ('test-1', 'test-2')`)
	}

	return processed, nil
}

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)
var nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)

func cleanHTMLText(s string) string {
	noTags := htmlTagRe.ReplaceAllString(s, " ")
	unescaped := html.UnescapeString(noTags)
	return strings.Join(strings.Fields(unescaped), " ")
}

func makeSlug(title, extID string) string {
	translit := map[rune]string{
		'а': "a", 'б': "b", 'в': "v", 'г': "h", 'ґ': "g", 'д': "d", 'е': "e", 'є': "ye",
		'ж': "zh", 'з': "z", 'и': "y", 'і': "i", 'ї': "yi", 'й': "y", 'к': "k", 'л': "l",
		'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u",
		'ф': "f", 'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch", 'ю': "yu",
		'я': "ya", 'ы': "y", 'э': "e", 'ё': "yo",
	}
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		if val, ok := translit[r]; ok {
			b.WriteString(val)
		} else if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	slug := strings.Trim(nonAlnumRe.ReplaceAllString(b.String(), "-"), "-")
	if slug == "" {
		slug = "product"
	}
	return fmt.Sprintf("%s-%s", slug, strings.ToLower(extID))
}

func handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	selectedCat := r.URL.Query().Get("cat")

	catRows, err := db.Query(r.Context(), `SELECT DISTINCT category FROM products WHERE in_stock = TRUE ORDER BY category`)
	var categories []string
	if err == nil {
		defer catRows.Close()
		for catRows.Next() {
			var c string
			if catRows.Scan(&c) == nil && c != "" {
				categories = append(categories, c)
			}
		}
	}

	var rowsQuery string
	var args []any
	if selectedCat != "" {
		rowsQuery = `SELECT id, title, slug, category, description, price_uah, image_url FROM products WHERE in_stock = TRUE AND category = $1 ORDER BY id DESC LIMIT 120`
		args = append(args, selectedCat)
	} else {
		rowsQuery = `SELECT id, title, slug, category, description, price_uah, image_url FROM products WHERE in_stock = TRUE ORDER BY id DESC LIMIT 120`
	}

	rows, err := db.Query(r.Context(), rowsQuery, args...)
	if err != nil {
		http.Error(w, "Database error", 500)
		return
	}
	defer rows.Close()

	var products []Product
	for rows.Next() {
		var p Product
		if err := rows.Scan(&p.ID, &p.Title, &p.Slug, &p.Category, &p.Description, &p.PriceUAH, &p.ImageURL); err == nil {
			products = append(products, p)
		}
	}

	data := map[string]any{
		"Products":    products,
		"Categories":  categories,
		"SelectedCat": selectedCat,
		"Success":     r.URL.Query().Get("ordered") == "1",
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	homeTmpl.Execute(w, data)

	homeTmpl.Execute(w, data)
}

func handleProductPage(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	var p Product
	err := db.QueryRow(r.Context(), `
		SELECT id, COALESCE(external_id, ''), title, slug, category, description, price_uah, image_url
		FROM products WHERE slug = $1 AND in_stock = TRUE`, slug).Scan(
		&p.ID, &p.ExternalID, &p.Title, &p.Slug, &p.Category, &p.Description, &p.PriceUAH, &p.ImageURL)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	productTmpl.Execute(w, p)
}

func handleSitemap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	rows, err := db.Query(r.Context(), `SELECT slug FROM products WHERE in_stock = TRUE ORDER BY id DESC LIMIT 2000`)
	if err != nil {
		http.Error(w, "DB error", 500)
		return
	}
	defer rows.Close()

	fmt.Fprintln(w, `<?xml version="1.0" encoding="UTF-8"?>`)
	fmt.Fprintln(w, `<urlset xmlns="http://sitemaps.org">`)
	fmt.Fprintln(w, `  <url><loc>https://sviy.pp.ua</loc><changefreq>daily</changefreq><priority>1.0</priority></url>`)
	for rows.Next() {
		var slug string
		if rows.Scan(&slug) == nil && slug != "" {
			fmt.Fprintf(w, "  <url><loc>https://sviy.pp.ua/product/%s</loc><changefreq>weekly</changefreq><priority>0.8</priority></url>\n", slug)
		}
	}
	fmt.Fprintln(w, `</urlset>`)
}

func handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "User-agent: *")
	fmt.Fprintln(w, "Allow: /")
	fmt.Fprintln(w, "Disallow: /admin/")
	fmt.Fprintln(w, "Sitemap: https://sviy.pp.ua/sitemap.xml")
}

func handleOrder(w http.ResponseWriter, r *http.Request) {
	productID, _ := strconv.Atoi(r.FormValue("product_id"))
	name := r.FormValue("name")
	phone := r.FormValue("phone")
	city := r.FormValue("city")
	branch := r.FormValue("branch")

var extID, productTitle string
var price int
err := db.QueryRow(r.Context(), `SELECT COALESCE(external_id, ''), title, price_uah FROM products WHERE id = $1`, productID).Scan(&extID, &productTitle, &price)
if err != nil {
http.Error(w, "Product not found", 400)
return
}
_, err = db.Exec(r.Context(),  `INSERT INTO orders (product_id, customer_name, customer_phone, delivery_city, nova_poshta_branch) VALUES ($1, $2, $3, $4, $5)`, productID, name, phone, city, branch)
if err != nil {
http.Error(w, "Failed to save order", 500)
return
}
go sendTelegramAlert(fmt.Sprintf("🐾 Нове замовлення на SVIY!\n\nТовар: %s\nАртикул постачальника: %s\nЦіна на сайті: %d грн\nКлієнт: %s\nТелефон: %s\nМісто: %s\nНова Пошта: %s",
productTitle, extID, price, name, phone, city, branch))
http.Redirect(w, r, "/?ordered=1", http.StatusSeeOther)
}
func sendTelegramAlert(text string) {
token := os.Getenv("TG_BOT_TOKEN")
chatID := os.Getenv("TG_CHAT_ID")
if token == "" || chatID == "" {
return
}
apiURL := "https://api." + "telegram.org/bot" + token + "/sendMessage"
http.PostForm(apiURL, url.Values{"chat_id": {chatID}, "text": {text}})
}
var homeTmpl = template.Must(template.New("index").Parse(`
<!DOCTYPE html>
<html lang="uk">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<title>SVIY — Зоотовари від українських виробників</title>
	<style>
body { font-family: system-ui, -apple-system, sans-serif; margin: 0; background: #f8fafc; color: #0f172a; }
header { background: #1e293b; color: #fff; padding: 1.5rem 1rem; text-align: center; }
header h1 { margin: 0; font-size: 1.8rem; letter-spacing: 1px; }
header p { margin: 0.4rem 0 0; color: #cbd5e1; font-size: 0.95rem; }
.badges { display: flex; justify-content: center; gap: 1rem; flex-wrap: wrap; margin-top: 0.8rem; font-size: 0.8rem; color: #94a3b8; }
.container { max-width: 1100px; margin: 1.5rem auto; padding: 0 1rem; }
.cats { display: flex; gap: 0.5rem; flex-wrap: wrap; margin-bottom: 1.5rem; }
.cat-btn { text-decoration: none; padding: 0.45rem 0.9rem; border-radius: 20px; background: #e2e8f0; color: #334155; font-size: 0.85rem; font-weight: 600; }
.cat-btn.active { background: #2563eb; color: #fff; }
.alert { background: #d1fae5; color: #065f46; padding: 1rem; border-radius: 8px; margin-bottom: 1.5rem; font-weight: 600; }
.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(280px, 1fr)); gap: 1.5rem; }
.card { background: #fff; border-radius: 12px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.06); display: flex; flex-direction: column; }
.card img { width: 100%; height: 220px; object-fit: contain; background: #fff; padding: 0.5rem; box-sizing: border-box; border-bottom: 1px solid #f1f5f9; }
.card-body { padding: 1.2rem; flex-grow: 1; display: flex; flex-direction: column; }
.cat { font-size: 0.72rem; text-transform: uppercase; color: #64748b; font-weight: 700; }
.title { font-size: 1.05rem; font-weight: 700; margin: 0.4rem 0; line-height: 1.35; }
.title a { color: #0f172a; text-decoration: none; }
.title a:hover { color: #2563eb; }
.desc { font-size: 0.85rem; color: #475569; flex-grow: 1; line-height: 1.4; }
.price { font-size: 1.3rem; font-weight: 800; color: #0f172a; margin: 1rem 0 0.8rem; }
form { display: flex; flex-direction: column; gap: 0.45rem; border-top: 1px solid #e2e8f0; padding-top: 0.8rem; }
input { padding: 0.55rem; border: 1px solid #cbd5e1; border-radius: 6px; font-size: 0.88rem; }
button { background: #2563eb; color: #fff; border: none; padding: 0.7rem; border-radius: 6px; font-weight: 600; cursor: pointer; font-size: 0.95rem; }
button:hover { background: #1d4ed8; }
	</style>
</head>
<body>
	<header>
		<h1>SVIY.PP.UA</h1>
		<p>Турбота про свого хвостатого • Українське виробництво</p>
		<div class="badges">
			<span>📦 Відправка Новою Поштою</span>
			<span>💳 Оплата при отриманні (накладений платіж)</span>
			<span>🇺🇦 Підтримуємо українських виробників</span>
		</div>
	</header>
	<div class="container">
		{{if .Success}}
			<div class="alert">✅ Дякуємо! Ваше замовлення прийнято. Менеджер зв'яжеться з вами найближчим часом.</div>
		{{end}}
		{{if .Categories}}
		<div class="cats">
			<a href="/" class="cat-btn {{if eq .SelectedCat ""}}active{{end}}">Усі товари</a>
			{{range .Categories}}
				<a href="/?cat={{.}}" class="cat-btn {{if eq $.SelectedCat .}}active{{end}}">{{.}}</a>
			{{end}}
		</div>
		{{end}}
		<div class="grid">
			{{range .Products}}
			<div class="card">
				<a href="/product/{{.Slug}}"><img src="{{.ImageURL}}" alt="{{.Title}}" loading="lazy"></a>
				<div class="card-body">
					<span class="cat">{{.Category}}</span>
					<div class="title"><a href="/product/{{.Slug}}">{{.Title}}</a></div>
					<div class="desc">{{.Description}}</div>
					<div class="price">{{.PriceUAH}} грн</div>
					<form method="POST" action="/order">
						<input type="hidden" name="product_id" value="{{.ID}}">
						<input type="text" name="name" placeholder="Ваше ім'я та прізвище" required>
						<input type="tel" name="phone" placeholder="+380..." required>
						<input type="text" name="city" placeholder="Місто (напр. Одеса)" required>
						<input type="text" name="branch" placeholder="Відділення Нової Пошти №" required>
						<button type="submit">Замовити без передоплати</button>
					</form>
				</div>
			</div>
			{{end}}
		</div>
	</div>
</body>
</html>`))

var productTmpl = template.Must(template.New("product").Parse(`<!DOCTYPE html>
<html lang="uk">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<title>{{.Title}} — купити в Україні | SVIY.PP.UA</title>
	<meta name="description" content="{{.Title}} за ціною {{.PriceUAH}} грн. {{.Description}} Доставка Новою Поштою без передоплати.">
	<style>
		body { font-family: system-ui, -apple-system, sans-serif; margin: 0; background: #f8fafc; color: #0f172a; }
		header { background: #1e293b; color: #fff; padding: 1rem; text-align: center; }
		header a { color: #fff; text-decoration: none; font-weight: 800; font-size: 1.4rem; }
		.container { max-width: 900px; margin: 2rem auto; padding: 0 1rem; }
		.back { display: inline-block; margin-bottom: 1rem; color: #2563eb; text-decoration: none; font-weight: 600; }
		.box { background: #fff; border-radius: 12px; padding: 1.5rem; box-shadow: 0 2px 10px rgba(0,0,0,0.06); display: grid; grid-template-columns: repeat(auto-fit, minmax(280px, 1fr)); gap: 2rem; }
		img { width: 100%; max-height: 360px; object-fit: contain; }
		.cat { font-size: 0.75rem; text-transform: uppercase; color: #64748b; font-weight: 700; }
		h1 { font-size: 1.5rem; margin: 0.5rem 0; }
		.price { font-size: 1.8rem; font-weight: 800; color: #16a34a; margin: 1rem 0; }
		.desc { color: #334155; line-height: 1.5; margin-bottom: 1.5rem; }
		form { display: flex; flex-direction: column; gap: 0.6rem; }
		input { padding: 0.65rem; border: 1px solid #cbd5e1; border-radius: 6px; font-size: 0.95rem; }
		button { background: #2563eb; color: #fff; border: none; padding: 0.85rem; border-radius: 6px; font-weight: 700; cursor: pointer; font-size: 1rem; }
	</style>
</head>
<body>
	<header><a href="/">SVIY.PP.UA</a></header>
	<div class="container">
		<a href="/" class="back">← Повернутися до каталогу</a>
		<div class="box">
			<div><img src="{{.ImageURL}}" alt="{{.Title}}"></div>
			<div>
				<span class="cat">{{.Category}}</span>
				<h1>{{.Title}}</h1>
				<div class="price">{{.PriceUAH}} грн</div>
				<div class="desc">{{.Description}}</div>
				<form method="POST" action="/order">
					<input type="hidden" name="product_id" value="{{.ID}}">
					<input type="text" name="name" placeholder="Ваше ім'я та прізвище" required>
					<input type="tel" name="phone" placeholder="+380..." required>
					<input type="text" name="city" placeholder="Місто (напр. Одеса)" required>
					<input type="text" name="branch" placeholder="Відділення Нової Пошти №" required>
					<button type="submit">Оформити замовлення (Нова Пошта)</button>
				</form>
			</div>
		</div>
	</div>
</body>
</html>`))
