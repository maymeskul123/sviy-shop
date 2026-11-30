# SVIY.PP.UA — Интернет-магазин зоотоваров (Go + PostgreSQL)

## Статус проекта (Запущен и работает в продакшене)
- **Витрина:** sviy.pp.ua (SSL Full + CDN через Cloudflare).
- **Backend:** Go 1.25 (multi-stage Dockerfile на Render, регион Frankfurt).
- **База данных:** PostgreSQL (Neon, регион Frankfurt, таблицы `products` и `orders`).
- **Каталог:** Автосинхронизация XML/YML-фида (1 143 товара, наценка `MARKUP_PERCENT=0`, цены по РРЦ поставщика).
- **Уведомления:** Telegram-бот (`TG_BOT_TOKEN` + `TG_CHAT_ID`) мгновенно присылает заказы с артикулом поставщика.
- **Мониторинг и SEO:** Пингер `/health` каждые 5 минут (UptimeRobot); отдельные страницы `/product/{slug}`, `sitemap.xml` и `robots.txt` добавлены в Google Search Console.

## Переменные окружения на Render (Environment)
- `DATABASE_URL` — строка подключения к Neon PostgreSQL
- `TG_BOT_TOKEN` — токен Telegram-бота
- `TG_CHAT_ID` — личный ID владельца в Telegram
- `FEED_URL` — ссылка на XML-фид поставщика
- `MARKUP_PERCENT` — `0` (работаем по РРЦ поставщика)
- `ADMIN_KEY` — секретный ключ для ручной синхронизации `/admin/sync?key=...`

## План на следующие сессии
1. **Маркетинг без бюджета:** выложить топ-лежаки и игрушки на OLX, в одесские чаты и снять первые короткие видео для TikTok/Reels со ссылкой на сайт.
2. **Улучшение UX:** вынести HTML-шаблоны в отдельные файлы (`//go:embed`), добавить строку поиска по товарам, пагинацию по страницам и футер с контактами.
