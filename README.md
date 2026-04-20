# Online Store Transactions

Go + PostgreSQL + Docker — демонстрация транзакций в REST API.

## Описание

Учебный проект по практической работе «Написание Transactions».  
Реализован HTTP-сервис на Go, который демонстрирует три сценария атомарных транзакций через REST API.

**Таблицы БД:**

| Таблица      | Поля                                              |
|--------------|---------------------------------------------------|
| Customers    | CustomerID, FirstName, LastName, Email (UNIQUE)   |
| Products     | ProductID, ProductName (UNIQUE), Price            |
| Orders       | OrderID, CustomerID, OrderDate, TotalAmount       |
| OrderItems   | OrderItemID, OrderID, ProductID, Quantity, Subtotal |

---

## Запуск

**Требования:** Docker, Docker Compose

```bash
# Сборка и запуск
docker compose up --build

# В фоне
docker compose up --build -d

# Остановка
docker compose down
```

Сервис поднимается на `http://localhost:8080`.  
База данных поднимается с healthcheck — приложение стартует только после того, как PostgreSQL готов принимать соединения.

---

## Эндпоинты

| Метод  | URL                          | Описание                     |
|--------|------------------------------|------------------------------|
| GET    | /health                      | Проверка доступности сервиса |
| POST   | /seed                        | Наполнить БД тестовыми данными |
| POST   | /reset                       | Очистить все таблицы (сброс счётчиков ID) |
| GET    | /customers                   | Список клиентов              |
| PATCH  | /customers/{id}/email        | Обновить email клиента       |
| GET    | /products                    | Список продуктов             |
| POST   | /products                    | Добавить продукт             |
| GET    | /orders                      | Список заказов               |
| POST   | /orders                      | Создать заказ                |
| GET    | /order-items                 | Список позиций заказов       |

---

## Защита проекта через API

### 0. Проверить, что сервис запущен

```bash
curl http://localhost:8080/health
```

```json
{"status": "ok"}
```

---

### 1. Очистить базу (если нужно начать с чистого листа)

```bash
curl -X POST http://localhost:8080/reset
```

```json
{"message": "all tables cleared"}
```

Сбрасывает все данные из `OrderItems`, `Orders`, `Products`, `Customers` и возвращает счётчики `ID` в `1`.

---

### 2. Заполнить тестовые данные

```bash
curl -X POST http://localhost:8080/seed
```

```json
{"message": "seed completed"}
```

Добавляет двух клиентов и три продукта (повторные вызовы безопасны — `ON CONFLICT DO NOTHING`).

---

### 3. Посмотреть начальное состояние

```bash
# Клиенты
curl http://localhost:8080/customers

# Продукты
curl http://localhost:8080/products
```

---

### Сценарий 1 — Создание заказа (транзакция)

В рамках одной транзакции:
- создаётся запись в `Orders`
- добавляются позиции в `OrderItems`
- пересчитывается `TotalAmount` через `SUM(Subtotal)`

```bash
curl -X POST http://localhost:8080/orders \
  -H "Content-Type: application/json" \
  -d '{
    "customer_id": 1,
    "items": [
      {"product_id": 1, "quantity": 1},
      {"product_id": 2, "quantity": 3}
    ]
  }'
```

```json
{"message": "order created", "order_id": 1}
```

**Проверить результат:**

```bash
# Заказ с итоговой суммой
curl http://localhost:8080/orders

# Позиции заказа с подсуммами
curl http://localhost:8080/order-items
```

---

### Сценарий 2 — Обновление email клиента (транзакция)

Атомарное обновление email. Если клиент не найден — транзакция откатывается, возвращается ошибка.

```bash
curl -X PATCH http://localhost:8080/customers/1/email \
  -H "Content-Type: application/json" \
  -d '{"email": "alice.new@example.com"}'
```

```json
{"customer_id": 1, "email": "alice.new@example.com", "message": "email updated"}
```

**Проверить — email изменился:**

```bash
curl http://localhost:8080/customers
```

**Проверить ошибку — несуществующий клиент:**

```bash
curl -X PATCH http://localhost:8080/customers/999/email \
  -H "Content-Type: application/json" \
  -d '{"email": "ghost@example.com"}'
```

```json
{"error": "customer with id 999 not found"}
```

---

### Сценарий 3 — Добавление продукта (транзакция)

Атомарное добавление нового продукта. Если БД в неконсистентном состоянии — транзакция откатывается.

```bash
curl -X POST http://localhost:8080/products \
  -H "Content-Type: application/json" \
  -d '{"product_name": "Keyboard", "price": 89.99}'
```

```json
{"message": "product created", "price": 89.99, "product_name": "Keyboard"}
```

**Проверить — продукт добавлен:**

```bash
curl http://localhost:8080/products
```

---

## Как устроены транзакции в коде

Все три сценария используют одну схему:

```go
tx, err := db.Begin()
defer tx.Rollback()   // откат, если Commit не был вызван

// ... SQL-операции через tx ...

tx.Commit()
```

- `defer tx.Rollback()` гарантирует откат при любой ошибке
- После `Commit()` вызов `Rollback()` — безопасная no-op операция
- Сценарий 1 выполняет несколько INSERT + UPDATE в одной транзакции

---

## Подключение к БД напрямую

```bash
docker exec -it online_store_db psql -U postgres -d online_store
```

```sql
SELECT * FROM Customers;
SELECT * FROM Products;
SELECT * FROM Orders;
SELECT * FROM OrderItems;

-- Заказы с именами клиентов
SELECT o.OrderID, c.FirstName, c.LastName, o.TotalAmount
FROM Orders o
JOIN Customers c ON o.CustomerID = c.CustomerID;

-- Детали заказа
SELECT oi.OrderID, p.ProductName, oi.Quantity, oi.Subtotal
FROM OrderItems oi
JOIN Products p ON oi.ProductID = p.ProductID;
```

---

## Стек

- **Go** — `database/sql` + `lib/pq`
- **PostgreSQL 16**
- **Docker** + **Docker Compose**
