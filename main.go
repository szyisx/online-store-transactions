package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	_ "github.com/lib/pq"
)

type App struct {
	db *sql.DB
}

type OrderItemInput struct {
	ProductID int `json:"product_id"`
	Quantity  int `json:"quantity"`
}

type CreateOrderRequest struct {
	CustomerID int              `json:"customer_id"`
	Items      []OrderItemInput `json:"items"`
}

type UpdateEmailRequest struct {
	Email string `json:"email"`
}

type CreateProductRequest struct {
	ProductName string  `json:"product_name"`
	Price       float64 `json:"price"`
}

func main() {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		log.Fatal("DATABASE_URL is not set")
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		log.Fatalf("sql.Open error: %v", err)
	}
	defer db.Close()

	if err := waitForDB(db, 10, 2*time.Second); err != nil {
		log.Fatalf("db connection error: %v", err)
	}

	log.Println("Connected to database")

	if err := createTables(db); err != nil {
		log.Fatalf("createTables error: %v", err)
	}

	app := &App{db: db}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", app.healthHandler)
	mux.HandleFunc("/seed", app.seedHandler)
	mux.HandleFunc("/reset", app.resetHandler)
	mux.HandleFunc("/orders", app.ordersHandler)
	mux.HandleFunc("/customers", app.customersHandler)
	mux.HandleFunc("/products", app.productsHandler)
	mux.HandleFunc("/order-items", app.orderItemsHandler)
	mux.HandleFunc("/customers/", app.customerEmailHandler)

	addr := ":8080"
	log.Printf("HTTP server started on %s\n", addr)

	if err := http.ListenAndServe(addr, logRequest(mux)); err != nil {
		log.Fatalf("server error: %v", err)
	}
}

func waitForDB(db *sql.DB, attempts int, delay time.Duration) error {
	var err error
	for i := 0; i < attempts; i++ {
		err = db.Ping()
		if err == nil {
			return nil
		}
		log.Printf("Waiting for database... attempt %d/%d: %v", i+1, attempts, err)
		time.Sleep(delay)
	}
	return err
}

func logRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %s", r.Method, r.URL.Path)
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{
		"error": message,
	})
}

func (a *App) healthHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if err := a.db.Ping(); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
	})
}

func (a *App) seedHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if err := seedData(a.db); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"message": "seed completed",
	})
}

func (a *App) resetHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if err := clearAll(a.db); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"message": "all tables cleared",
	})
}

func clearAll(db *sql.DB) error {
	// TRUNCATE с CASCADE сбрасывает все зависимые таблицы разом,
	// RESTART IDENTITY сбрасывает счётчики SERIAL обратно в 1.
	_, err := db.Exec(`
		TRUNCATE TABLE OrderItems, Orders, Products, Customers
		RESTART IDENTITY CASCADE
	`)
	return err
}

func (a *App) ordersHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var req CreateOrderRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid json")
			return
		}

		if len(req.Items) == 0 {
			writeError(w, http.StatusBadRequest, "items must not be empty")
			return
		}

		orderID, err := placeOrder(a.db, req.CustomerID, req.Items)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		writeJSON(w, http.StatusCreated, map[string]any{
			"message":  "order created",
			"order_id": orderID,
		})

	case http.MethodGet:
		rows, err := a.db.Query(`
			SELECT OrderID, CustomerID, OrderDate, TotalAmount
			FROM Orders
			ORDER BY OrderID
		`)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer rows.Close()

		orders := make([]map[string]any, 0)
		for rows.Next() {
			var orderID, customerID int
			var orderDate time.Time
			var totalAmount float64

			if err := rows.Scan(&orderID, &customerID, &orderDate, &totalAmount); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}

			orders = append(orders, map[string]any{
				"order_id":     orderID,
				"customer_id":  customerID,
				"order_date":   orderDate,
				"total_amount": totalAmount,
			})
		}
		if err := rows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		writeJSON(w, http.StatusOK, orders)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) customerEmailHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	path := strings.TrimPrefix(r.URL.Path, "/customers/")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[1] != "email" {
		writeError(w, http.StatusNotFound, "route not found")
		return
	}

	customerID, err := strconv.Atoi(parts[0])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid customer id")
		return
	}

	var req UpdateEmailRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}

	if req.Email == "" {
		writeError(w, http.StatusBadRequest, "email is required")
		return
	}

	if err := updateCustomerEmail(a.db, customerID, req.Email); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"message":     "email updated",
		"customer_id": customerID,
		"email":       req.Email,
	})
}

func (a *App) productsHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var req CreateProductRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid json")
			return
		}

		if req.ProductName == "" {
			writeError(w, http.StatusBadRequest, "product_name is required")
			return
		}

		if err := addProduct(a.db, req.ProductName, req.Price); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		writeJSON(w, http.StatusCreated, map[string]any{
			"message":      "product created",
			"product_name": req.ProductName,
			"price":        req.Price,
		})

	case http.MethodGet:
		rows, err := a.db.Query(`
			SELECT ProductID, ProductName, Price
			FROM Products
			ORDER BY ProductID
		`)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer rows.Close()

		products := make([]map[string]any, 0)
		for rows.Next() {
			var productID int
			var productName string
			var price float64

			if err := rows.Scan(&productID, &productName, &price); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}

			products = append(products, map[string]any{
				"product_id":   productID,
				"product_name": productName,
				"price":        price,
			})
		}
		if err := rows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		writeJSON(w, http.StatusOK, products)

	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (a *App) customersHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	rows, err := a.db.Query(`
		SELECT CustomerID, FirstName, LastName, Email
		FROM Customers
		ORDER BY CustomerID
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	customers := make([]map[string]any, 0)
	for rows.Next() {
		var customerID int
		var firstName, lastName, email string

		if err := rows.Scan(&customerID, &firstName, &lastName, &email); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		customers = append(customers, map[string]any{
			"customer_id": customerID,
			"first_name":  firstName,
			"last_name":   lastName,
			"email":       email,
		})
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, customers)
}

func (a *App) orderItemsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	rows, err := a.db.Query(`
		SELECT OrderItemID, OrderID, ProductID, Quantity, Subtotal
		FROM OrderItems
		ORDER BY OrderItemID
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	items := make([]map[string]any, 0)
	for rows.Next() {
		var orderItemID, orderID, productID, quantity int
		var subtotal float64

		if err := rows.Scan(&orderItemID, &orderID, &productID, &quantity, &subtotal); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		items = append(items, map[string]any{
			"order_item_id": orderItemID,
			"order_id":      orderID,
			"product_id":    productID,
			"quantity":      quantity,
			"subtotal":      subtotal,
		})
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, items)
}

func createTables(db *sql.DB) error {
	query := `
	CREATE TABLE IF NOT EXISTS Customers (
		CustomerID SERIAL PRIMARY KEY,
		FirstName TEXT NOT NULL,
		LastName  TEXT NOT NULL,
		Email     TEXT NOT NULL UNIQUE
	);

	CREATE TABLE IF NOT EXISTS Products (
		ProductID   SERIAL PRIMARY KEY,
		ProductName TEXT NOT NULL UNIQUE,
		Price       NUMERIC(10,2) NOT NULL CHECK (Price >= 0)
	);

	CREATE TABLE IF NOT EXISTS Orders (
		OrderID      SERIAL PRIMARY KEY,
		CustomerID   INT NOT NULL REFERENCES Customers(CustomerID),
		OrderDate    TIMESTAMP NOT NULL,
		TotalAmount  NUMERIC(10,2) NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS OrderItems (
		OrderItemID SERIAL PRIMARY KEY,
		OrderID     INT NOT NULL REFERENCES Orders(OrderID) ON DELETE CASCADE,
		ProductID   INT NOT NULL REFERENCES Products(ProductID),
		Quantity    INT NOT NULL CHECK (Quantity > 0),
		Subtotal    NUMERIC(10,2) NOT NULL CHECK (Subtotal >= 0)
	);

	CREATE UNIQUE INDEX IF NOT EXISTS products_productname_idx ON Products (ProductName);
	`
	_, err := db.Exec(query)
	return err
}

func seedData(db *sql.DB) error {
	query := `
	INSERT INTO Customers (FirstName, LastName, Email)
	VALUES
		('Alice', 'Johnson', 'alice@example.com'),
		('Bob', 'Smith', 'bob@example.com')
	ON CONFLICT (Email) DO NOTHING;

	INSERT INTO Products (ProductName, Price)
	VALUES
		('Laptop', 1200.00),
		('Mouse', 25.50),
		('Monitor', 300.00)
	ON CONFLICT (ProductName) DO NOTHING;
	`
	_, err := db.Exec(query)
	return err
}

func placeOrder(db *sql.DB, customerID int, items []OrderItemInput) (int, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var orderID int
	err = tx.QueryRow(`
		INSERT INTO Orders (CustomerID, OrderDate, TotalAmount)
		VALUES ($1, $2, 0)
		RETURNING OrderID
	`, customerID, time.Now()).Scan(&orderID)
	if err != nil {
		return 0, err
	}

	for _, item := range items {
		var price float64

		err := tx.QueryRow(`
			SELECT Price
			FROM Products
			WHERE ProductID = $1
		`, item.ProductID).Scan(&price)
		if err != nil {
			return 0, fmt.Errorf("cannot get price for product %d: %w", item.ProductID, err)
		}

		subtotal := price * float64(item.Quantity)

		_, err = tx.Exec(`
			INSERT INTO OrderItems (OrderID, ProductID, Quantity, Subtotal)
			VALUES ($1, $2, $3, $4)
		`, orderID, item.ProductID, item.Quantity, subtotal)
		if err != nil {
			return 0, err
		}
	}

	_, err = tx.Exec(`
		UPDATE Orders
		SET TotalAmount = (
			SELECT COALESCE(SUM(Subtotal), 0)
			FROM OrderItems
			WHERE OrderID = $1
		)
		WHERE OrderID = $1
	`, orderID)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}

	return orderID, nil
}

func updateCustomerEmail(db *sql.DB, customerID int, newEmail string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	result, err := tx.Exec(`
		UPDATE Customers
		SET Email = $1
		WHERE CustomerID = $2
	`, newEmail, customerID)
	if err != nil {
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return fmt.Errorf("customer with id %d not found", customerID)
	}

	return tx.Commit()
}

func addProduct(db *sql.DB, productName string, price float64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		INSERT INTO Products (ProductName, Price)
		VALUES ($1, $2)
	`, productName, price)
	if err != nil {
		return err
	}

	return tx.Commit()
}
