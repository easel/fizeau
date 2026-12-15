package modelmatch

import (
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestNormalizeModelID(t *testing.T) {
	t.Run("exact match", func(t *testing.T) {
		result, err := NormalizeModelID("qwen3-coder-next", []string{"qwen3-coder-next", "llama3.1-8b"})
		require.NoError(t, err)
		assert.Equal(t, "qwen3-coder-next", result)
	})

	t.Run("exact match case insensitive", func(t *testing.T) {
		result, err := NormalizeModelID("Qwen3-Coder-Next", []string{"qwen3-coder-next", "llama3.1-8b"})
		require.NoError(t, err)
		assert.Equal(t, "qwen3-coder-next", result)
	})

	t.Run("suffix match normalizes bare name to prefixed", func(t *testing.T) {
		result, err := NormalizeModelID("qwen3-coder-next", []string{"qwen/qwen3-coder-next", "llama3.1-8b"})
		require.NoError(t, err)
		assert.Equal(t, "qwen/qwen3-coder-next", result)
	})

	t.Run("suffix match case insensitive", func(t *testing.T) {
		result, err := NormalizeModelID("QWEN3-CODER-NEXT", []string{"qwen/qwen3-coder-next"})
		require.NoError(t, err)
		assert.Equal(t, "qwen/qwen3-coder-next", result)
	})

	t.Run("separator normalization resolves a single concrete model", func(t *testing.T) {
		result, err := NormalizeModelID("qwen36", []string{"Qwen-3.6-27b-MLX-8bit"})
		require.NoError(t, err)
		assert.Equal(t, "Qwen-3.6-27b-MLX-8bit", result)
	})

	t.Run("ambiguous suffix match returns error", func(t *testing.T) {
		_, err := NormalizeModelID("foo", []string{"org1/foo", "org2/foo"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ambiguous")
		assert.Contains(t, err.Error(), "org1/foo")
		assert.Contains(t, err.Error(), "org2/foo")
	})

	t.Run("no match returns original", func(t *testing.T) {
		result, err := NormalizeModelID("nonexistent", []string{"qwen/qwen3-coder-next", "llama3.1-8b"})
		require.NoError(t, err)
		assert.Equal(t, "nonexistent", result)
	})

	t.Run("empty requested returns empty", func(t *testing.T) {
		result, err := NormalizeModelID("", []string{"qwen/qwen3-coder-next"})
		require.NoError(t, err)
		assert.Equal(t, "", result)
	})

	t.Run("empty catalog returns original", func(t *testing.T) {
		result, err := NormalizeModelID("foo", nil)
		require.NoError(t, err)
		assert.Equal(t, "foo", result)
	})

	t.Run("standard pin skips a fast sibling", func(t *testing.T) {
		result, err := NormalizeModelID("grok-4.5", []string{"x-ai/grok-4.5", "x-ai/grok-4.5-fast"})
		require.NoError(t, err)
		assert.Equal(t, "x-ai/grok-4.5", result)
	})

	t.Run("fast-only catalog does not substitute a fast variant", func(t *testing.T) {
		result, err := NormalizeModelID("grok-4.5", []string{"grok-4.5-fast"})
		require.NoError(t, err)
		assert.Equal(t, "grok-4.5", result)
	})

	t.Run("exact fast pin still resolves", func(t *testing.T) {
		result, err := NormalizeModelID("grok-4.5-fast", []string{"x-ai/grok-4.5-fast"})
		require.NoError(t, err)
		assert.Equal(t, "x-ai/grok-4.5-fast", result)
	})

	t.Run("longer non-fast sibling stays ambiguous", func(t *testing.T) {
		_, err := NormalizeModelID("gpt-5.6-terra", []string{"openai/gpt-5.6-terra", "openai/gpt-5.6-terra-pro"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ambiguous")
		assert.Contains(t, err.Error(), "openai/gpt-5.6-terra")
		assert.Contains(t, err.Error(), "openai/gpt-5.6-terra-pro")
	})
}

// localMLXCatalog is an invented local MLX model list used to exercise
// substring matching across quantization variants that share a family prefix.
var localMLXCatalog = []string{
	"Qwen3.5-122B-A10B-RAM-100GB-MLX",
	"MiniMax-M2.5-MLX-4bit",
	"Qwen3-Coder-Next-MLX-4bit",
	"gemma-4-31B-it-MLX-4bit",
	"Qwen3.5-27B-4bit",
	"Qwen3.5-27B-Claude-4.6-Opus-Distilled-MLX-4bit",
	"Qwen3.6-35B-A3B-4bit",
	"Qwen3.6-35B-A3B-nvfp4",
	"gpt-oss-20b-MXFP4-Q8",
}

func TestMatchModelIDs(t *testing.T) {
	cases := []struct {
		name      string
		requested string
		catalog   []string
		want      []string
	}{
		{
			name:      "qwen36 normalizes to a single concrete model",
			requested: "qwen36",
			catalog:   []string{"Qwen-3.6-27b-MLX-8bit"},
			want:      []string{"Qwen-3.6-27b-MLX-8bit"},
		},
		{
			name:      "qwen3.6 matches both quantization variants",
			requested: "qwen3.6",
			catalog:   localMLXCatalog,
			want:      []string{"Qwen3.6-35B-A3B-4bit", "Qwen3.6-35B-A3B-nvfp4"},
		},
		{
			name:      "qwen/qwen3.6 strips the vendor prefix and matches same variants",
			requested: "qwen/qwen3.6",
			catalog:   localMLXCatalog,
			want:      []string{"Qwen3.6-35B-A3B-4bit", "Qwen3.6-35B-A3B-nvfp4"},
		},
		{
			name:      "case-insensitive uppercase request matches lowercase-normalized catalog",
			requested: "QWEN3.6",
			catalog:   localMLXCatalog,
			want:      []string{"Qwen3.6-35B-A3B-4bit", "Qwen3.6-35B-A3B-nvfp4"},
		},
		{
			name:      "qwen3.5-27b matches the plain 4bit AND the distilled variant (this is the real 404 case)",
			requested: "qwen3.5-27b",
			catalog:   localMLXCatalog,
			want:      []string{"Qwen3.5-27B-4bit", "Qwen3.5-27B-Claude-4.6-Opus-Distilled-MLX-4bit"},
		},
		{
			name:      "qwen3-coder-next is a single match",
			requested: "qwen3-coder-next",
			catalog:   localMLXCatalog,
			want:      []string{"Qwen3-Coder-Next-MLX-4bit"},
		},
		{
			name:      "gpt-oss-20b is a single match",
			requested: "gpt-oss-20b",
			catalog:   localMLXCatalog,
			want:      []string{"gpt-oss-20b-MXFP4-Q8"},
		},
		{
			name:      "minimax case-insensitive substring match",
			requested: "minimax",
			catalog:   localMLXCatalog,
			want:      []string{"MiniMax-M2.5-MLX-4bit"},
		},
		{
			name:      "qwen matches every Qwen-family entry",
			requested: "qwen",
			catalog:   localMLXCatalog,
			want: []string{
				"Qwen3.5-122B-A10B-RAM-100GB-MLX",
				"Qwen3-Coder-Next-MLX-4bit",
				"Qwen3.5-27B-4bit",
				"Qwen3.5-27B-Claude-4.6-Opus-Distilled-MLX-4bit",
				"Qwen3.6-35B-A3B-4bit",
				"Qwen3.6-35B-A3B-nvfp4",
			},
		},
		{
			name:      "nothing matches nothing",
			requested: "nonexistent-foo",
			catalog:   localMLXCatalog,
			want:      nil,
		},
		{
			name:      "empty request returns empty",
			requested: "",
			catalog:   localMLXCatalog,
			want:      nil,
		},
		{
			name:      "whitespace-only request returns empty",
			requested: "   ",
			catalog:   localMLXCatalog,
			want:      nil,
		},
		{
			name:      "empty catalog returns empty",
			requested: "qwen3.6",
			catalog:   nil,
			want:      nil,
		},
		{
			name:      "catalog ordering is preserved in the result",
			requested: "qwen3.5",
			catalog: []string{
				"Qwen3.5-27B-4bit",
				"Qwen3.5-122B-A10B-RAM-100GB-MLX",
				"Qwen3.5-27B-Claude-4.6-Opus-Distilled-MLX-4bit",
			},
			want: []string{
				"Qwen3.5-27B-4bit",
				"Qwen3.5-122B-A10B-RAM-100GB-MLX",
				"Qwen3.5-27B-Claude-4.6-Opus-Distilled-MLX-4bit",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Match(tc.requested, tc.catalog)
			assert.Equal(t, tc.want, got)
		})
	}
}
