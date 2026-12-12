package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

//go:embed web/*
var assets embed.FS

type account struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Balance int64  `json:"balanceCents"`
}
type request struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Cents int64  `json:"cents"`
}
type entry struct {
	Account string `json:"account"`
	Delta   int64  `json:"deltaCents"`
}
type transfer struct {
	ID string `json:"id"`
	request
	Entries [2]entry `json:"entries"`
}
type ledger struct {
	mu       sync.Mutex
	accounts [2]account
	history  []transfer
	keys     map[string]transfer
}

func newLedger() *ledger {
	return &ledger{accounts: [2]account{{"checking", "Corriente de prueba", 1000}, {"savings", "Ahorro de prueba", 0}}, keys: make(map[string]transfer)}
}

var (
	keyPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{8,72}$`)
	errInvalid  = errors.New("Selecciona dos cuentas distintas y un importe positivo en centavos.")
	errKey      = errors.New("La clave de reintento no es válida.")
	errConflict = errors.New("La clave ya se usó para una transferencia diferente.")
	errFunds    = errors.New("Saldo ficticio insuficiente.")
	errCapacity = errors.New("El historial de la sesión está lleno. Reinicia el laboratorio.")
)

func (l *ledger) move(key string, input request) (transfer, bool, error) {
	if !keyPattern.MatchString(key) {
		return transfer{}, false, errKey
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if t, ok := l.keys[key]; ok {
		if input != t.request {
			return transfer{}, false, errConflict
		}
		return t, true, nil
	}
	from, to := -1, -1
	for i, a := range l.accounts {
		if a.ID == input.From {
			from = i
		}
		if a.ID == input.To {
			to = i
		}
	}
	if from < 0 || to < 0 || from == to || input.Cents <= 0 {
		return transfer{}, false, errInvalid
	}
	if input.Cents > l.accounts[from].Balance {
		return transfer{}, false, errFunds
	}
	if len(l.history) >= 200 {
		return transfer{}, false, errCapacity
	}
	t := transfer{
		ID: fmt.Sprintf("SIM-%04d", len(l.history)+1), request: input,
		Entries: [2]entry{{input.From, -input.Cents}, {input.To, input.Cents}},
	}
	l.accounts[from].Balance -= input.Cents
	l.accounts[to].Balance += input.Cents
	l.history = append(l.history, t)
	l.keys[key] = t
	return t, false, nil
}
func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func renderError(w http.ResponseWriter, status int, text string) {
	respond(w, status, map[string]string{"error": text})
}

const address = "127.0.0.1:8080"

func app(l *ledger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/ledger", func(w http.ResponseWriter, _ *http.Request) {
		l.mu.Lock()
		accounts := l.accounts
		history := append([]transfer{}, l.history...)
		l.mu.Unlock()
		respond(w, http.StatusOK, map[string]any{"accounts": accounts, "history": history})
	})
	mux.HandleFunc("POST /api/transfers", func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && origin != "http://"+r.Host {
			renderError(w, http.StatusForbidden, "Origen no permitido.")
			return
		}
		media, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if e != nil || media != "application/json" {
			renderError(w, http.StatusUnsupportedMediaType, "Usa application/json.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		var input request
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(&input); err != nil {
			renderError(w, http.StatusBadRequest, "Cuerpo JSON no válido.")
			return
		}
		if err := d.Decode(new(any)); err != io.EOF {
			renderError(w, http.StatusBadRequest, "Envía un solo objeto JSON.")
			return
		}
		t, replay, err := l.move(r.Header.Get("Idempotency-Key"), input)
		if err != nil {
			status := http.StatusBadRequest
			switch err {
			case errFunds, errConflict:
				status = http.StatusConflict
			case errCapacity:
				status = http.StatusServiceUnavailable
			}
			renderError(w, status, err.Error())
			return
		}
		status := http.StatusCreated
		if replay {
			status = http.StatusOK
		}
		respond(w, status, map[string]any{"transfer": t, "replayed": replay})
	})
	web, _ := fs.Sub(assets, "web")
	static := http.FileServerFS(web)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/demo.css", "/demo.js", "/portal-hellheim.svg":
			static.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != address && r.Host != "localhost:8080" {
			http.Error(w, "Solo localhost.", http.StatusBadRequest)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", strings.Join([]string{"default-src 'none'", "style-src 'self'", "script-src 'self'", "connect-src 'self'", "img-src 'self'", "form-action 'none'", "base-uri 'none'", "frame-ancestors 'none'"}, "; "))
		mux.ServeHTTP(w, r)
	})
}
func main() {
	server := &http.Server{Addr: address, Handler: app(newLedger()), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second}
	log.Printf("Laboratorio con datos ficticios: http://%s", address)
	log.Fatal(server.ListenAndServe())
}
