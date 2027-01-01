package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/manifest"
)

type paymentStub struct {
	reply    string
	attempts int
}

func (p *paymentStub) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	p.attempts++
	status, body := http.StatusOK, `{"id":"pi_example"}`
	if p.reply == "Bank unavailable" {
		status, body = http.StatusServiceUnavailable, p.reply
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestOrders(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	socket := os.Getenv("ORDERS_SOCKET")
	if !strings.HasPrefix(socket, "/tmp/af-orders.") {
		t.Fatal("run with orders.sh")
	}
	pool, err := pgxpool.New(ctx, "host="+socket+" user=postgres dbname=postgres sslmode=disable")
	must(err)
	defer pool.Close()
	migration, err := os.ReadFile("examples/go-api/migrations/0001_init.sql")
	must(err)
	_, err = pool.Exec(ctx, string(migration))
	must(err)
	app, err := manifest.Load("examples/go-api/antifailure.yaml")
	must(err)
	if len(app.Invariants) < 2 {
		t.Fatal("missing example database checks")
	}
	api := routes(pool)
	bank := &paymentStub{}
	stripe.Transport = bank

	runner := exec.CommandContext(ctx, "node", "runner/scripts/checkout/orders.mjs")
	runner.Stderr = os.Stderr
	choices, err := runner.StdoutPipe()
	must(err)
	observations, err := runner.StdinPipe()
	must(err)
	must(runner.Start())
	defer func() {
		if runner.ProcessState == nil {
			_ = runner.Process.Kill()
			_ = runner.Wait()
		}
	}()
	in, out := json.NewDecoder(choices), json.NewEncoder(observations)
	quantity, journeys := 0, 0
	for {
		var choice struct{ Action, Reply string }
		if err := in.Decode(&choice); err == io.EOF {
			break
		} else {
			must(err)
		}
		response := httptest.NewRecorder()
		var action, screen string
		switch choice.Action {
		case "Buy 1", "Buy 2", "Buy 3":
			journeys++
			if journeys > 12 {
				t.Fatal("too many journeys")
			}
			_, err = pool.Exec(ctx, "TRUNCATE orders RESTART IDENTITY")
			must(err)
			bank.attempts = 0
			_, err = fmt.Sscanf(choice.Action, "Buy %d", &quantity)
			must(err)
			api.ServeHTTP(response, httptest.NewRequest("GET", "/customers", nil))
			var customers []customer
			must(json.Unmarshal(response.Body.Bytes(), &customers))
			if response.Code != 200 || len(customers) == 0 || customers[0].ID != 1 {
				t.Fatal("missing example customer")
			}
			action, screen = choice.Action, fmt.Sprintf("Pay for %d", quantity)
		case "Place order", "Retry":
			if quantity == 0 || bank.attempts >= 2 {
				t.Fatal("unexpected payment")
			}
			action = "Place order"
			if bank.attempts == 1 {
				action = "Retry"
			}
			if choice.Reply != "Approved" && choice.Reply != "Bank unavailable" {
				t.Fatal("unexpected payment reply")
			}
			bank.reply = choice.Reply
			body := fmt.Sprintf(`{"customer_id":1,"total_cents":%d}`, quantity*100)
			req := httptest.NewRequest("POST", "/orders", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			api.ServeHTTP(response, req)
			switch response.Code {
			case http.StatusCreated:
				var saved order
				must(json.Unmarshal(response.Body.Bytes(), &saved))
				if saved.CustomerID != 1 || saved.TotalCents != quantity*100 || saved.PaymentIntent != "pi_example" {
					t.Fatal("wrong order in API response")
				}
				screen = "Order confirmed"
			case http.StatusBadGateway:
				if !strings.Contains(response.Body.String(), "Bank unavailable") {
					t.Fatal("unexpected payment error")
				}
				screen = fmt.Sprintf("Bank unavailable for %d", quantity)
			default:
				t.Fatalf("POST /orders: %d", response.Code)
			}
		default:
			t.Fatal("unexpected action")
		}
		checks := invariant.Run(ctx, pool, app.Invariants, invariant.Options{})
		if !checks.Held() {
			t.Fatalf("database checks after %s: %+v", action, checks.Results)
		}
		var orders []int
		var valid bool
		must(pool.QueryRow(ctx, `SELECT ARRAY(
    SELECT total_cents / 100 FROM orders ORDER BY id
  ), NOT EXISTS (
    SELECT FROM orders WHERE customer_id <> 1 OR total_cents % 100 <> 0
  )`).Scan(&orders, &valid))
		if !valid {
			t.Fatal("wrong customer or fractional item in saved order")
		}
		must(out.Encode(map[string]any{
			"action": action,
			"result": map[string]any{
				"screen": screen, "orders": orders, "quantity": quantity, "attempts": bank.attempts,
			},
		}))
	}
	must(runner.Wait())
	if journeys != 12 {
		t.Fatalf("ran %d journeys, want 12", journeys)
	}
}
