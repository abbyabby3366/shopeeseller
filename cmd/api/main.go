package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"golang.org/x/crypto/bcrypt"
)

type Submission struct {
	ID          string    `json:"id,omitempty" bson:"_id,omitempty"`
	ShopName    string    `json:"shopName" bson:"shopName"`
	CompanyName string    `json:"companyName" bson:"companyName"`
	SSMNumber   string    `json:"ssmNumber" bson:"ssmNumber"`
	ICFront     string    `json:"icFront" bson:"icFront"`
	ICBack      string    `json:"icBack" bson:"icBack"`
	Language    string    `json:"language" bson:"language"`
	SubmittedAt time.Time `json:"submittedAt" bson:"submittedAt"`
}

type AdminUser struct {
	ID       string    `json:"id,omitempty" bson:"_id,omitempty"`
	Username string    `json:"username" bson:"username"`
	Password string    `json:"password" bson:"password"`
	Created  time.Time `json:"created" bson:"created"`
}

type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type Session struct {
	Token  string    `json:"token"`
	Expiry time.Time `json:"expiry"`
}

var db *mongo.Database
var sessions = make(map[string]string) // token -> username

func main() {
	mongoURI := os.Getenv("MONGO_URI")
	if mongoURI == "" {
		mongoURI = "mongodb://localhost:27017"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	clientOpts := options.Client().ApplyURI(mongoURI)
	client, err := mongo.Connect(ctx, clientOpts)
	if err != nil {
		log.Fatalf("Failed to connect to MongoDB: %v", err)
	}
	defer client.Disconnect(ctx)

	db = client.Database("shopeeseller")
	collection := db.Collection("submissions")

	// Create index for faster queries
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "submittedAt", Value: -1}},
	})
	if err != nil {
		log.Printf("Warning: Failed to create index: %v", err)
	}

	// Initialize default admin if not exists
	initDefaultAdmin(ctx)

	// Routes
	http.HandleFunc("/api/submit", handleSubmit)
	http.HandleFunc("/api/submissions", getSubmissions)
	http.HandleFunc("/api/admin/login", adminLogin)
	http.HandleFunc("/api/admin/logout", adminLogout)
	http.HandleFunc("/api/admin/submissions", adminGetSubmissions)
	http.HandleFunc("/api/admin/stats", adminStats)
	http.HandleFunc("/health", healthCheck)

	// Static files for admin dashboard
	fs := http.FileServer(http.Dir("/var/www/shopeeseller"))
	http.Handle("/admin/", http.StripPrefix("/admin/", fs))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	log.Printf("Server starting on port %s", port)
	log.Fatal(http.ListenAndServe(":"+port, nil))
}

func initDefaultAdmin(ctx context.Context) {
	adminCollection := db.Collection("admins")
	count, _ := adminCollection.CountDocuments(ctx, bson.M{"username": "admin"})
	if count == 0 {
		hashedPassword, _ := bcrypt.GenerateFromPassword([]byte("changeme123"), bcrypt.DefaultCost)
		admin := AdminUser{
			Username: "admin",
			Password: string(hashedPassword),
			Created:  time.Now(),
		}
		adminCollection.InsertOne(ctx, admin)
		log.Println("Default admin created: admin / changeme123 (please change after first login)")
	}
}

func handleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var submission Submission
	if err := json.NewDecoder(r.Body).Decode(&submission); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	submission.SubmittedAt = time.Now()
	submission.Language = r.Header.Get("X-Language")
	if submission.Language == "" {
		submission.Language = "en"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	result, err := db.Collection("submissions").InsertOne(ctx, submission)
	if err != nil {
		log.Printf("Insert error: %v", err)
		http.Error(w, "Failed to save", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"id":      result.InsertedID,
	})
}

func getSubmissions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	apiKey := r.Header.Get("X-API-Key")
	expectedKey := os.Getenv("API_KEY")
	if apiKey != expectedKey {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cursor, err := db.Collection("submissions").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "submittedAt", Value: -1}}))
	if err != nil {
		http.Error(w, "Failed to query", http.StatusInternalServerError)
		return
	}
	defer cursor.Close(ctx)

	var submissions []Submission
	if err := cursor.All(ctx, &submissions); err != nil {
		http.Error(w, "Failed to decode", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(submissions)
}

func adminLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var admin AdminUser
	err := db.Collection("admins").FindOne(ctx, bson.M{"username": req.Username}).Decode(&admin)
	if err != nil {
		http.Error(w, "Invalid credentials", http.StatusUnauthorized)
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(admin.Password), []byte(req.Password)); err != nil {
		http.Error(w, "Invalid credentials", http.StatusUnauthorized)
		return
	}

	// Create session token
	token := generateToken()
	sessions[token] = req.Username

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"token":   token,
	})
}

func adminLogout(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get("Authorization")
	if token != "" {
		delete(sessions, token)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"success": "true"})
}

func adminGetSubmissions(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get("Authorization")
	if token == "" || sessions[token] == "" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cursor, err := db.Collection("submissions").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "submittedAt", Value: -1}}))
	if err != nil {
		http.Error(w, "Failed to query", http.StatusInternalServerError)
		return
	}
	defer cursor.Close(ctx)

	var submissions []Submission
	if err := cursor.All(ctx, &submissions); err != nil {
		http.Error(w, "Failed to decode", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(submissions)
}

func adminStats(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get("Authorization")
	if token == "" || sessions[token] == "" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	totalCount, _ := db.Collection("submissions").CountDocuments(ctx, bson.M{})
	todayStart := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day(), 0, 0, 0, 0, time.UTC)
	todayCount, _ := db.Collection("submissions").CountDocuments(ctx, bson.M{"submittedAt": bson.M{"$gte": todayStart}})

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"total":    totalCount,
		"today":    todayCount,
		"username": sessions[token],
	})
}

func healthCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func generateToken() string {
	return time.Now().Format("20060102150405") + "-" + randomString(16)
}

func randomString(n int) string {
	const letters = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		b[i] = letters[time.Now().UnixNano()%int64(len(letters))]
		time.Sleep(1 * time.Millisecond)
	}
	return string(b)
}
