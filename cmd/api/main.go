package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type Submission struct {
	ID           string    `json:"id,omitempty" bson:"_id,omitempty"`
	ShopName     string    `json:"shopName" bson:"shopName"`
	CompanyName  string    `json:"companyName" bson:"companyName"`
	SSMNumber    string    `json:"ssmNumber" bson:"ssmNumber"`
	ICFront      string    `json:"icFront" bson:"icFront"`
	ICBack       string    `json:"icBack" bson:"icBack"`
	Language     string    `json:"language" bson:"language"`
	SubmittedAt  time.Time `json:"submittedAt" bson:"submittedAt"`
}

var db *mongo.Database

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

	http.HandleFunc("/api/submit", handleSubmit)
	http.HandleFunc("/api/submissions", getSubmissions)
	http.HandleFunc("/health", healthCheck)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	log.Printf("Server starting on port %s", port)
	log.Fatal(http.ListenAndServe(":"+port, nil))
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

	// Simple auth - in production use proper auth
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

func healthCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
