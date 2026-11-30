# SVIY.PP.UA — Нишевый зоомагазин (Украина, дропшиппинг)

## 1. Бизнес-концепция
- **Домен:** sviy.pp.ua (регистратор NIC.UA, делегирован на NS-серверы Cloudflare).
- **Ниша:** Товары для домашних животных от украинских производителей (ортопедические лежаки, автогамаки, натуральные сушеные лакомства, игрушки) по модели дропшиппинг без закупки на склад.
- **Бюджет инфраструктуры:** 0 грн / $0 в месяц.

## 2. Текущий технический стек (всё запущено и работает)
- **Backend:** Go 1.25 (`net/http`, `html/template`, `://github.com`), упакован в multi-stage `Dockerfile` (Alpine).
- **База данных:** PostgreSQL на **Neon.tech** (проект `sviy-shop`, регион `AWS Europe Central 1 / Frankfurt`, включен `Connection pooling`).
  - Таблица `products`: `id`, `external_id`, `title`, `slug`, `category`, `description`, `price_uah`, `image_url`, `in_stock`, `created_at`.
  - Таблица `orders`: `id`, `product_id`, `customer_name`, `customer_phone`, `delivery_city`, `nova_poshta_branch`, `status`, `created_at`.
- **Хостинг:** **Render.com** (Web Service `sviy-shop`, регион `Frankfurt (EU Central)`, тариф `Free $0/month`, ручной деплой через `Manual Deploy -> Deploy latest commit`).
  - Переменные окружения (Environment Variables) в Render:
    - `DATABASE_URL` — строка подключения к Neon (не хранить в коде!).
    - `TG_BOT_TOKEN` — токен Telegram-бота (запланировано).
    - `TG_CHAT_ID` — личный ID владельца в Telegram (запланировано).
- **DNS и SSL:** **Cloudflare**
  - Записи `CNAME` для `@` и `www` направлены на `sviy-shop.onrender.com` (Proxy status: `Proxied`).
  - Режим шифрования: `SSL/TLS -> Overview -> Full`.

## 3. Что уже реализовано в коде (`main.go`)
- Эндпоинт здоровья `GET /health` (для пингера UptimeRobot).
- Главная витрина `GET /` с выводом товаров из PostgreSQL.
- Прием заявок `POST /order` (сохранение в таблицу `orders` + фоновая отправка уведомления в Telegram через `sendTelegramAlert`).

## 4. План дальнейших доработок (Roadmap)
1. **Telegram-уведомления и анти-сон:** создать бота в `@BotFather`, узнать ID в `@userinfobot`, прописать `TG_BOT_TOKEN` и `TG_CHAT_ID` в Render; добавить `/health` в UptimeRobot (интервал 5 мин).
2. **SEO-архитектура:** добавить в `main.go` отдельные страницы товаров `GET /product/{slug}` с микроразметкой `Schema.org/Product`, динамический `GET /sitemap.xml` и `GET /robots.txt`, зарегистрировать сайт в Google Search Console.
3. **Автоматизация каталога:** написать фоновую горутину-парсер YML/XML-фидов украинских дроп-поставщиков (`encoding/xml`) с автоматической наценкой и обновлением остатков.
4. **Трафик без бюджета:** размещение топ-позиций на OLX, короткие видео в TikTok/Reels/Shorts, локальные чаты Одессы.
