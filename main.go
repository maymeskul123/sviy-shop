package main

import (
	"context"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Product struct {
	ID          int
	Title       string
	Slug        string
	Category    string
	Description string
	PriceUAH    int
	ImageURL    string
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

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	})
	mux.HandleFunc("GET /", handleHome)
	mux.HandleFunc("POST /order", handleOrder)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	log.Printf("SVIY Shop started on :%s", port)
	log.Fatal(http.ListenAndServe(":"+port, mux))
}

func handleHome(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	rows, err := db.Query(r.Context(), `
		SELECT id, title, slug, category, description, price_uah, image_url 
		FROM products WHERE in_stock = TRUE ORDER BY id DESC`)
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
		"Products": products,
		"Success":  r.URL.Query().Get("ordered") == "1",
	}
	tmpl.Execute(w, data)
}

func handleOrder(w http.ResponseWriter, r *http.Request) {
	productID, _ := strconv.Atoi(r.FormValue("product_id"))
	name := r.FormValue("name")
	phone := r.FormValue("phone")
	city := r.FormValue("city")
	branch := r.FormValue("branch")

	var productTitle string
	var price int
	err := db.QueryRow(r.Context(), `SELECT title, price_uah FROM products WHERE id = $1`, productID).Scan(&productTitle, &price)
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

	go sendTelegramAlert(fmt.Sprintf("🐾 Нове замовлення на SVIY!\n\nТовар: %s (%d грн)\nКлієнт: %s\nТелефон: %s\nМісто: %s\nНова Пошта: %s",
		productTitle, price, name, phone, city, branch))

	http.Redirect(w, r, "/?ordered=1", http.StatusSeeOther)
}

func sendTelegramAlert(text string) {
	token := os.Getenv("TG_BOT_TOKEN")
	chatID := os.Getenv("TG_CHAT_ID")
	if token == "" || chatID == "" {
		return
	}
	apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", token)	
	http.PostForm(apiURL, url.Values{"chat_id": {chatID}, "text": {text}})
}

var tmpl = template.Must(template.New("index").Parse(`<!DOCTYPE html>
<html lang="uk">
<head>
	<meta charset="UTF-8">
	<meta name="viewport" content="width=device-width, initial-scale=1.0">
	<title>SVIY — Товари для твого хвостатого друга</title>
	<style>
		body { font-family: system-ui, sans-serif; margin: 0; background: #f8f9fa; color: #212529; }
		header { background: #1e293b; color: #fff; padding: 1.5rem; text-align: center; }
		header h1 { margin: 0; font-size: 1.8rem; letter-spacing: 1px; }
		header p { margin: 0.3rem 0 0; color: #cbd5e1; }
		.container { max-width: 1000px; margin: 2rem auto; padding: 0 1rem; }
		.alert { background: #d1fae5; color: #065f46; padding: 1rem; border-radius: 8px; margin-bottom: 1.5rem; font-weight: 600; }
		.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(290px, 1fr)); gap: 1.5rem; }
		.card { background: #fff; border-radius: 12px; overflow: hidden; box-shadow: 0 2px 8px rgba(0,0,0,0.06); display: flex; flex-direction: column; }
		.card img { width: 100%; height: 220px; object-fit: cover; }
		.card-body { padding: 1.2rem; flex-grow: 1; display: flex; flex-direction: column; }
		.cat { font-size: 0.75rem; text-transform: uppercase; color: #64748b; font-weight: 700; }
		.title { font-size: 1.15rem; font-weight: 700; margin: 0.4rem 0; }
		.desc { font-size: 0.9rem; color: #475569; flex-grow: 1; }
		.price { font-size: 1.3rem; font-weight: 800; color: #0f172a; margin: 1rem 0; }
		form { display: flex; flex-direction: column; gap: 0.5rem; border-top: 1px solid #e2e8f0; padding-top: 0.8rem; }
		input { padding: 0.55rem; border: 1px solid #cbd5e1; border-radius: 6px; font-size: 0.9rem; }
		button { background: #2563eb; color: #fff; border: none; padding: 0.7rem; border-radius: 6px; font-weight: 600; cursor: pointer; }
		button:hover { background: #1d4ed8; }
	</style>
</head>
<body>
	<header>
		<h1>SVIY.PP.UA</h1>
		<p>Турбота про свого хвостатого • Українське виробництво</p>
	</header>
	<div class="container">
		{{if .Success}}
			<div class="alert">✅ Дякуємо! Ваше замовлення прийнято. Менеджер зв'яжеться з вами найближчим часом.</div>
		{{end}}
		<div class="grid">
			{{range .Products}}
			<div class="card">
				<img src="{{.ImageURL}}" alt="{{.Title}}">
				<div class="card-body">
					<span class="cat">{{.Category}}</span>
					<div class="title">{{.Title}}</div>
					<div class="desc">{{.Description}}</div>
					<div class="price">{{.PriceUAH}} грн</div>
					<form method="POST" action="/order">
						<input type="hidden" name="product_id" value="{{.ID}}">
						<input type="text" name="name" placeholder="Ваше ім'я та прізвище" required>
						<input type="tel" name="phone" placeholder="+380..." required>
						<input type="text" name="city" placeholder="Місто (напр. Одеса)" required>
						<input type="text" name="branch" placeholder="Відділення Нової Пошти №" required>
						<button type="submit">Замовити</button>
					</form>
				</div>
			</div>
			{{end}}
		</div>
	</div>
</body>
</html>`))
