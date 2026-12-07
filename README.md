# Smart Inventory Management System

A backend for a shop or warehouse, written in Go with chi, GORM and PostgreSQL. It manages products, tracks stock, records every stock change and who made it, and lists products that are running low. Users register and log in, and every inventory endpoint needs a login token.

## Run it

You need Go 1.26+ and PostgreSQL.

```sh
createdb inventory
cp .env.example .env
# In .env, set JWT_SECRET to the output of: openssl rand -hex 32
go run .
```

The server listens on `http://localhost:8080`. Tables are created automatically on startup. The server refuses to start if `JWT_SECRET` is missing or shorter than 32 characters.

## Log in first

**1. Register** (once):

```sh
curl -X POST localhost:8080/auth/register -H 'Content-Type: application/json' \
  -d '{"name":"Wasim","email":"wasim@example.com","password":"secret123"}'
```

**2. Log in** to get a token. It is valid for 24 hours.

```sh
curl -X POST localhost:8080/auth/login -H 'Content-Type: application/json' \
  -d '{"email":"wasim@example.com","password":"secret123"}'
```

```json
{"token":"eyJhbGciOi...","token_type":"Bearer","expires_at":"2026-12-03T15:48:15+05:30","user":{"id":1,"name":"Wasim","email":"wasim@example.com"}}
```

**3. Send the token** with every other request, in the header `Authorization: Bearer <token>`. In a terminal, save it once:

```sh
TOKEN=eyJhbGciOi...        # paste your token
curl localhost:8080/products -H "Authorization: Bearer $TOKEN"
```

In Postman, open the **Auth** tab, choose **Bearer Token**, and paste the token. If you set it on the collection, every request inherits it.

Without a valid token, protected endpoints return `401`. When the token expires, log in again.

## Endpoints

🔓 = public, 🔒 = needs a token

| | Method | Endpoint | Purpose |
|---|---|---|---|
| 🔓 | POST | `/auth/register` | Create an account: `name`, `email`, `password` (8 to 72 characters) |
| 🔓 | POST | `/auth/login` | Get a token: `email`, `password` |
| 🔒 | GET | `/auth/me` | The logged-in user |
| 🔒 | POST | `/products` | Create a product (optionally with starting stock) |
| 🔒 | GET | `/products` | List products. `?q=` searches name and SKU, `?category_id=`, `?page=`, `?limit=` |
| 🔒 | GET | `/products/{id}` | Get one product |
| 🔒 | PUT | `/products/{id}` | Update name, SKU, price, min stock, category or supplier. Fields left out stay unchanged. Send `"category_id": 0` or `"supplier_id": 0` to remove it |
| 🔒 | DELETE | `/products/{id}` | Delete a product (its history is kept) |
| 🔒 | POST | `/stock/in` | Add stock (purchase arrived) |
| 🔒 | POST | `/stock/out` | Remove stock (sale) |
| 🔒 | GET | `/stock/history` | Stock movements, newest first. `?product_id=`, `?type=IN\|OUT\|INITIAL`, `?from=`, `?to=`, `?page=`, `?limit=` |
| 🔒 | GET | `/stock/low` | Products below their minimum, and how many to restock |
| 🔒 | GET | `/inventory/summary` | Product count, total units, inventory value, units in and out |
| 🔒 | GET / POST | `/categories` | List or create categories |
| 🔒 | DELETE | `/categories/{id}` | Delete a category. Refused with 409 while a product is still in it |
| 🔒 | GET / POST | `/suppliers` | List or create suppliers |
| 🔒 | DELETE | `/suppliers/{id}` | Delete a supplier. Refused with 409 while a product still has it |
| 🔒 | POST | `/bills/scan` | Read a bill (multipart field `file`: JPEG, PNG, WebP, GIF or PDF, up to 10 MB) with AI (Gemini, free, or Claude). Returns its lines matched to existing products by SKU, then name. Saves nothing. Needs `GEMINI_API_KEY` or `ANTHROPIC_API_KEY`, otherwise `503` |
| 🔒 | POST | `/bills/import` | Save reviewed bill lines in one transaction: `{"supplier_id", "note", "items": [{"product_id", "quantity"} or {"name", "sku", "price", "category_id", "quantity"}]}`. Existing products are restocked, new ones created |
| 🔓 | GET | `/health` | Returns `{"status":"ok"}` |

Errors always look like `{"error": "message"}`.

| Status | Meaning |
|---|---|
| 400 | The request is invalid (missing field, bad JSON, unknown field) |
| 401 | Missing, invalid or expired token, or a wrong email or password at login |
| 404 | The product or route doesn't exist |
| 409 | The SKU, category name or email is already taken |
| 422 | The request is valid but would make stock negative |

## The five scenarios

All of these need `-H "Authorization: Bearer $TOKEN"` (see [Log in first](#log-in-first)).

**1. Add a new product.** Starting stock is recorded in the history as `INITIAL`.

```sh
curl -X POST localhost:8080/products -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"Keyboard","sku":"KB-001","price":1000,"stock":20,"min_stock":5}'
```

`category_id` and `supplier_id` are optional. If you send them, they must be the `id` of a category or supplier you have already created.

**2. Stock in.** 30 more keyboards arrive. The same product goes from 20 to 50.

```sh
curl -X POST localhost:8080/stock/in -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"product_id":1,"quantity":30,"note":"Purchase"}'
```

**3. Stock out.** A customer buys 5, so stock goes from 50 to 45. Selling more than you have returns 422 and nothing changes.

```sh
curl -X POST localhost:8080/stock/out -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"product_id":1,"quantity":5,"note":"Sale"}'
```

```json
{"error":"insufficient stock: requested 100, only 45 in stock"}
```

**4. Low-stock alert.** A mouse with 5 in stock and a minimum of 10:

```sh
curl localhost:8080/stock/low -H "Authorization: Bearer $TOKEN"
```

```json
{"data":[{"id":2,"name":"Mouse","sku":"MOU-001","stock":5,"min_stock":10,"restock_needed":5}],"total":1}
```

A product is low when stock is **below** its minimum. Stock equal to the minimum is not low. A product with `min_stock` 0 is never low.

**5. Stock history.** This answers "why did we have 50 yesterday and 35 today?" and "who changed the stock?":

```sh
curl 'localhost:8080/stock/history?product_id=1' -H "Authorization: Bearer $TOKEN"
```

Each entry has the type, the signed quantity, stock before and after, the note, who made the change (`user_id` and `performed_by`), and when. Read oldest to newest, it looks like this:

| Type | Quantity | Before → After | Note | By |
|---|---|---|---|---|
| INITIAL | +20 | 0 → 20 | initial stock | Wasim |
| IN | +30 | 20 → 50 | Purchase | Wasim |
| OUT | −5 | 50 → 45 | Sale | Asha |
| OUT | −10 | 45 → 35 | Sale | Asha |

For dates, `from` and `to` take `YYYY-MM-DD` (server time zone) or a full RFC 3339 time. A plain date for `to` includes that whole day.

## How login works

- **Passwords** are hashed with bcrypt before saving. The hash is never included in any response.
- **Emails** are stored in lowercase, so `Wasim@Example.com` and `wasim@example.com` are the same account.
- **Login** gives the same `401 invalid email or password` for an unknown email and for a wrong password, so it doesn't reveal which accounts exist.
- **Tokens** are JWTs signed with HS256 using `JWT_SECRET`. A token contains the user's ID, name and email and expires after 24 hours. Tokens signed with another key, tampered with, expired, or using `"alg": "none"` are rejected. The tests check each of these.
- **Who changed stock** comes from the token, not the request body, so nobody can record a change under someone else's name. Sending `performed_by` in a body is rejected as an unknown field.

The code is in [internal/auth/auth.go](internal/auth/auth.go) (passwords and tokens) and [internal/handler/auth.go](internal/handler/auth.go) (endpoints and the `RequireAuth` middleware).

## Configuration

All settings come from environment variables, or from `.env` when running locally.

| Variable | Default | Purpose |
|---|---|---|
| `DATABASE_URL` | `postgres://localhost:5432/inventory?sslmode=disable` | Postgres connection string |
| `PORT` | `8080` | Port to listen on. Hosting platforms set this for you |
| `JWT_SECRET` | none (required) | Signs login tokens. At least 32 random characters |
| `CORS_ALLOWED_ORIGINS` | `http://localhost:5173,http://localhost:3000` | Websites allowed to call the API from a browser, comma-separated |
| `ALLOW_REGISTRATION` | `true` | Set to `false` to stop new sign-ups |

## Calling the API from React

Browsers only let a page call an API on a different address if the API allows that page's origin (CORS). The React dev servers on `localhost:5173` (Vite) and `localhost:3000` (Create React App) are allowed by default. When you deploy the frontend, add its URL to `CORS_ALLOWED_ORIGINS`, for example `http://localhost:5173,https://my-inventory.vercel.app`. If the origin isn't in the list, the browser console shows a "blocked by CORS policy" error.

A small helper that adds the token to every request (`src/api.js`):

```js
const API_URL = import.meta.env.VITE_API_URL; // http://localhost:8080, or your deployed URL

export async function api(path, { method = "GET", body } = {}) {
  const token = localStorage.getItem("token");
  const res = await fetch(`${API_URL}${path}`, {
    method,
    headers: {
      "Content-Type": "application/json",
      ...(token && { Authorization: `Bearer ${token}` }),
    },
    body: body ? JSON.stringify(body) : undefined,
  });

  if (res.status === 401) {
    localStorage.removeItem("token"); // token missing or expired: log in again
  }
  const data = res.status === 204 ? null : await res.json();
  if (!res.ok) throw new Error(data?.error ?? `Request failed (${res.status})`);
  return data;
}
```

Using it:

```js
// Log in and keep the token
const { token, user } = await api("/auth/login", { method: "POST", body: { email, password } });
localStorage.setItem("token", token);

// Then call anything
const { data: products, total } = await api("/products?page=1&limit=20");
await api("/stock/out", { method: "POST", body: { product_id: 7, quantity: 2, note: "Sale" } });
```

Put `VITE_API_URL=http://localhost:8080` in the React project's `.env`. On the frontend host, set it to the deployed API URL.

Keeping the token in `localStorage` is the simplest approach and fine for learning. The trade-off is that any script running on your page can read it, so don't add untrusted third-party scripts.

## Deploy (Render + Neon)

**1. Database on [Neon](https://neon.tech).** Create a project and copy its connection string (`postgres://...neon.tech/neondb?sslmode=require`).

**2. API on [Render](https://render.com).** The quickest way is the Blueprint in [render.yaml](render.yaml): New → **Blueprint** → pick this repo → paste the Neon connection string as `DATABASE_URL` → Apply. Render creates the service and generates `JWT_SECRET` for you.

To set it up by hand instead: New → Web Service → connect this GitHub repo, then:

| Setting | Value |
|---|---|
| Runtime | Go |
| Build command | `go build -o app .` |
| Start command | `./app` |
| Health check path | `/health` |

Environment variables:

| Key | Value |
|---|---|
| `DATABASE_URL` | the Neon connection string |
| `JWT_SECRET` | a new value from `openssl rand -hex 32` (not your local one) |
| `CORS_ALLOWED_ORIGINS` | `http://localhost:5173` for now. Add the frontend URL once it's deployed |
| `ALLOW_REGISTRATION` | `true` at first |

**3. First use.** Open `https://<your-service>.onrender.com/health`. Register your account, then change `ALLOW_REGISTRATION` to `false` in Render so strangers can't sign up. Render redeploys automatically when you change a variable or push to GitHub.

A free Render service goes to sleep when it isn't used, so the first request afterwards is slow. Check Render and Neon for their current free-tier limits.

## Stock rules and how they are enforced

1. **Stock only changes through `/stock/in` and `/stock/out`.** `PUT /products/{id}` with a `stock` field returns 400. The update query also leaves the stock column out, so editing a product's name can't overwrite a sale happening at the same moment.
2. **Every change is recorded.** The new stock and its history entry are saved in one database transaction, so either both are saved or neither is.
3. **Stock never goes negative**, enforced in two places:
   - In Go, stock out locks the product row (`SELECT ... FOR UPDATE`) before checking the quantity. If 25 sales of 1 unit arrive at once with 10 in stock, exactly 10 succeed. The test `TestConcurrentSalesDoNotOversell` checks this. When the lock is removed, all 25 succeed and the test fails.
   - In Postgres, a `CHECK (stock >= 0)` constraint refuses negative stock even if some future code skips the Go check.

All of this lives in [internal/inventory/stock.go](internal/inventory/stock.go).

## Project layout

```
main.go                     loads config, connects to Postgres, starts the server
internal/
  models/models.go          User, Product, Category, Supplier, StockMovement
  database/database.go      connection and migrations
  auth/                     password hashing and login tokens
  inventory/                stock rules: create product, stock in/out, low stock, history, summary
  handler/                  HTTP handlers, routes and the login middleware
  testdb/                   gives each test fresh tables in a real Postgres
```

Handlers do simple create, read, update and delete directly with GORM. Anything that touches stock goes through the `inventory` package.

## Tests

The tests run against a real Postgres, not mocks, because the rules being tested (row locks, check constraints, unique SKUs and emails) live in the database.

```sh
createdb inventory_test
TEST_DATABASE_URL='postgres://localhost:5432/inventory_test?sslmode=disable' go test ./...
```

Without `TEST_DATABASE_URL` the database tests are skipped. Each test package uses its own schema inside `inventory_test` and wipes it at the start of every test, so never point this at a database with real data.

## Design choices

- **Registration is all or nothing.** With `ALLOW_REGISTRATION=true` anyone can sign up, and every user can do everything. For a real shop, add roles (for example admin and staff) and let only an admin create accounts.
- **Deleting a product is a soft delete.** It disappears from the API, but its history stays and its SKU can be reused by a new product.
- **Price is a `float64` in Go but `NUMERIC(12,2)` in Postgres**, so stored prices and the inventory value calculated in SQL are exact to the paisa. If you later do money arithmetic in Go (invoices, tax), switch to integer paise or a decimal type.
- **Tokens can't be revoked before they expire.** Logging out means the client deletes its token. Revoking tokens early would need refresh tokens or a block list.
- **Tables are created with GORM `AutoMigrate`.** This is fine while learning. For production, use versioned migrations (for example golang-migrate or goose).

## Next steps

Roles and permissions, limits on login attempts, purchase orders, sales, and multiple warehouses.
