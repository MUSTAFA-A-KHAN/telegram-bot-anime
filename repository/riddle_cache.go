package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const riddleCacheCollection = "RiddleCache"

// CachedRiddle represents a generated riddle stored in MongoDB for instant repeat replies.
type CachedRiddle struct {
	Word      string    `bson:"_id"`
	Riddle    string    `bson:"riddle"`
	Model     string    `bson:"model"`
	CreatedAt time.Time `bson:"created_at"`
}

// RiddleCache implements service.RiddleCacheStore backed by MongoDB.
type RiddleCache struct {
	client *mongo.Client
}

// NewRiddleCache creates a MongoDB-backed riddle cache using the existing Telegram database.
func NewRiddleCache(client *mongo.Client) *RiddleCache {
	return &RiddleCache{client: client}
}

func normalizeRiddleKey(word string) string {
	return strings.ToLower(strings.TrimSpace(word))
}

func (rc *RiddleCache) collection() *mongo.Collection {
	return rc.client.Database("Telegram").Collection(riddleCacheCollection)
}

// Get returns a cached riddle for the word if present.
func (rc *RiddleCache) Get(ctx context.Context, word string) (string, bool, error) {
	if rc == nil || rc.client == nil {
		return "", false, nil
	}
	key := normalizeRiddleKey(word)
	if key == "" {
		return "", false, nil
	}

	opCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var doc CachedRiddle
	err := rc.collection().FindOne(opCtx, bson.M{"_id": key}).Decode(&doc)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return "", false, nil
		}
		return "", false, err
	}
	if strings.TrimSpace(doc.Riddle) == "" {
		return "", false, nil
	}
	return doc.Riddle, true, nil
}

// Save upserts a generated riddle for the word into MongoDB.
func (rc *RiddleCache) Save(ctx context.Context, word, riddle, model string) error {
	if rc == nil || rc.client == nil {
		return nil
	}
	key := normalizeRiddleKey(word)
	if key == "" || strings.TrimSpace(riddle) == "" {
		return nil
	}

	opCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	doc := CachedRiddle{
		Word:      key,
		Riddle:    strings.TrimSpace(riddle),
		Model:     model,
		CreatedAt: time.Now().UTC(),
	}
	opts := options.Update().SetUpsert(true)
	_, err := rc.collection().UpdateOne(opCtx, bson.M{"_id": key}, bson.M{"$set": doc}, opts)
	return err
}
