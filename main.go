package main

import (
	"context"
	"encoding/xml"
	"embed"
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

//go:embed home.html product.html
var templatesFS embed.FS

var (
	homeTmpl    = template.Must(template.ParseFS(templatesFS, "home.html"))
	productTmpl = template.Must(template.ParseFS(templatesFS, "product.html"))
)

func handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	selectedCat := strings.TrimSpace(r.URL.Query().Get("cat"))
	searchQuery := strings.TrimSpace(r.URL.Query().Get("q"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	perPage := 36
	offset := (page - 1) * perPage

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

	whereClauses := []string{"in_stock = TRUE"}
	var args []any
	argIdx := 1

	if selectedCat != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("category = $%d", argIdx))
		args = append(args, selectedCat)
		argIdx++
	}
	if searchQuery != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("(title ILIKE $%d OR description ILIKE $%d)", argIdx, argIdx))
		args = append(args, "%"+searchQuery+"%")
		argIdx++
	}

	whereSQL := strings.Join(whereClauses, " AND ")

	var totalCount int
	_ = db.QueryRow(r.Context(), "SELECT COUNT(*) FROM products WHERE "+whereSQL, args...).Scan(&totalCount)
	totalPages := int(math.Ceil(float64(totalCount) / float64(perPage)))
	if totalPages < 1 {
		totalPages = 1
	}

	querySQL := fmt.Sprintf(`SELECT id, title, slug, category, description, price_uah, image_url FROM products WHERE %s ORDER BY id DESC LIMIT $%d OFFSET $%d`,
		whereSQL, argIdx, argIdx+1)
	argsWithLimit := append(args, perPage, offset)

	rows, err := db.Query(r.Context(), querySQL, argsWithLimit...)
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

	supportUser := strings.TrimPrefix(os.Getenv("TG_SUPPORT_USER"), "@")

	var pageNumbers []int
	startPage := page - 2
	if startPage < 1 {
		startPage = 1
	}
	endPage := page + 2
	if endPage > totalPages {
		endPage = totalPages
	}
	for i := startPage; i <= endPage; i++ {
		pageNumbers = append(pageNumbers, i)
	}
	
	data := map[string]any{
		"Products":    products,
		"Categories":  categories,
		"SelectedCat": selectedCat,
		"SearchQuery": searchQuery,
		"Page":        page,
		"PrevPage":    page - 1,
		"NextPage":    page + 1,
		"TotalPages":  totalPages,
		"TotalCount":  totalCount,
		"SupportUser": supportUser,
		"Success":     r.URL.Query().Get("ordered") == "1",
		"PageNumbers": pageNumbers,
		"ShowFirst":   startPage > 1,
		"ShowLast":    endPage < totalPages,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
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
	data := map[string]any{
		"Product": p,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	productTmpl.Execute(w, data)
}

func handleSitemap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	rows, err := db.Query(r.Context(), `SELECT slug FROM products WHERE in_stock = TRUE ORDER BY id DESC LIMIT 2000`)
	if err != nil {
		http.Error(w, "DB error", 500)
		return
	}
	defer rows.Close()

	baseURL := "https://sviy." + "pp.ua"
	fmt.Fprintln(w, `<?xml version="1.0" encoding="UTF-8"?>`)
	fmt.Fprintln(w, `<urlset xmlns="http://sitemaps.org">`)
	fmt.Fprintf(w, "  <url><loc>%s/</loc><changefreq>daily</changefreq><priority>1.0</priority></url>\n", baseURL)
	for rows.Next() {
		var slug string
		if rows.Scan(&slug) == nil && slug != "" {
			fmt.Fprintf(w, "  <url><loc>%s/product/%s</loc><changefreq>weekly</changefreq><priority>0.8</priority></url>\n", baseURL, slug)
		}
	}
	fmt.Fprintln(w, `</urlset>`)
}

func handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	baseURL := "https://sviy." + "pp.ua"
	fmt.Fprintln(w, "User-agent: *")
	fmt.Fprintln(w, "Allow: /")
	fmt.Fprintln(w, "Disallow: /admin/")
	fmt.Fprintf(w, "Sitemap: %s/sitemap.xml\n", baseURL)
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

	_, err = db.Exec(r.Context(), `
		INSERT INTO orders (product_id, customer_name, customer_phone, delivery_city, nova_poshta_branch)
		VALUES ($1, $2, $3, $4, $5)`, productID, name, phone, city, branch)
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
