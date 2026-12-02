package config

import (
	"os"
	"strconv"
	"time"
)

type Config struct {
	Addr      string
	DataDir   string
	AuthToken string
	TZ        string

	MergeWindow time.Duration
	IdleTimeout time.Duration

	SummaryMinRunes int
	EmbedMaxRunes   int
	LLMMaxRunes     int

	Workers       int
	QueueSize     int
	RatePerSec    float64
	MaxAttempts   int
	RetryBase     time.Duration
	SweepInterval time.Duration

	SummaryTimeout    time.Duration
	EmbedTimeout      time.Duration
	QueryEmbedTimeout time.Duration

	LLMBaseURL   string
	LLMAPIKey    string
	LLMModel     string
	EmbedBaseURL string
	EmbedAPIKey  string
	EmbedModel   string
	HashDim      int

	TopK            int
	Before          int
	After           int
	MaxTokens       int
	MaxMessageRunes int
	MaxToolRunes    int
	VecWeight       float64
}

func Load() Config {
	return Config{
		Addr:      str("QAMEM_ADDR", ":8080"),
		DataDir:   str("QAMEM_DATA_DIR", "./data"),
		AuthToken: str("QAMEM_AUTH_TOKEN", ""),
		TZ:        str("QAMEM_TZ", "UTC"),

		MergeWindow: dur("QAMEM_MERGE_WINDOW", 2*time.Minute),
		IdleTimeout: dur("QAMEM_IDLE_TIMEOUT", 4*time.Hour),

		SummaryMinRunes: integer("QAMEM_SUMMARY_MIN_RUNES", 600),
		EmbedMaxRunes:   integer("QAMEM_EMBED_MAX_RUNES", 2000),
		LLMMaxRunes:     integer("QAMEM_LLM_MAX_RUNES", 12000),

		Workers:       integer("QAMEM_WORKERS", 4),
		QueueSize:     integer("QAMEM_QUEUE_SIZE", 10000),
		RatePerSec:    float("QAMEM_RATE_PER_SEC", 5),
		MaxAttempts:   integer("QAMEM_MAX_ATTEMPTS", 3),
		RetryBase:     dur("QAMEM_RETRY_BASE", 2*time.Second),
		SweepInterval: dur("QAMEM_SWEEP_INTERVAL", 5*time.Second),

		SummaryTimeout:    dur("QAMEM_SUMMARY_TIMEOUT", 60*time.Second),
		EmbedTimeout:      dur("QAMEM_EMBED_TIMEOUT", 10*time.Second),
		QueryEmbedTimeout: dur("QAMEM_QUERY_EMBED_TIMEOUT", 800*time.Millisecond),

		LLMBaseURL:   str("QAMEM_LLM_BASE_URL", ""),
		LLMAPIKey:    str("QAMEM_LLM_API_KEY", ""),
		LLMModel:     str("QAMEM_LLM_MODEL", ""),
		EmbedBaseURL: str("QAMEM_EMBED_BASE_URL", ""),
		EmbedAPIKey:  str("QAMEM_EMBED_API_KEY", ""),
		EmbedModel:   str("QAMEM_EMBED_MODEL", ""),
		HashDim:      integer("QAMEM_HASH_DIM", 256),

		TopK:            integer("QAMEM_TOP_K", 5),
		Before:          integer("QAMEM_NEIGHBORS_BEFORE", 1),
		After:           integer("QAMEM_NEIGHBORS_AFTER", 2),
		MaxTokens:       integer("QAMEM_MAX_TOKENS", 4000),
		MaxMessageRunes: integer("QAMEM_MAX_MESSAGE_RUNES", 800),
		MaxToolRunes:    integer("QAMEM_MAX_TOOL_RUNES", 300),
		VecWeight:       float("QAMEM_VEC_WEIGHT", 0.8),
	}
}

func str(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func integer(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func float(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil {
		return v
	}
	return def
}

func dur(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return v
	}
	return def
}
