package cccd

// Config holds operational and image validation parameters for the CCCD OCR/AI service.
type Config struct {
	// Gemini API settings
	GeminiAPIKey           string
	GeminiModel            string
	GeminiTimeoutSec       float64
	GeminiMaxRetries       int
	GeminiQuotaCooldownSec float64
	// GeminiFallbackModels is the model rotation order used when the primary model is
	// out of quota (429), missing (404), timing out or returning 5xx.
	GeminiFallbackModels []string

	// Image validation thresholds (compatible with FPT.AI Reader recommendations)
	MaxUploadBytes int
	MinImageWidth  int
	MinImageHeight int
	MaxImageEdge   int
	MinSharpness   float64
	MinBrightness  float64
	MaxBrightness  float64

	// Advanced image preprocessing settings
	EnableExifOrientation   bool
	EnableCardCropDeskew    bool
	EnableEnhancement       bool
	CLAHEClipLimit          float64
	SharpenAmount           float64
	HardRejectMinSharpness  float64
	HardRejectMinBrightness float64
	HardRejectMaxBrightness float64

	// Pipeline execution settings
	MaxConcurrency       int
	SecondPassOnConflict bool
}

// DefaultConfig returns the standard production configuration matching Python's Settings.
func DefaultConfig() Config {
	return Config{
		GeminiModel:             DefaultGeminiVisionModel,
		GeminiTimeoutSec:        45.0,
		GeminiMaxRetries:        2,
		GeminiQuotaCooldownSec:  60.0,
		MaxUploadBytes:          5 * 1024 * 1024, // 5 MB
		MinImageWidth:           0,               // Relaxed: allow arbitrary resolutions and orientations
		MinImageHeight:          0,               // Relaxed: allow portrait/square orientations
		MaxImageEdge:            1280,
		MinSharpness:            0.0, // Relaxed: let Gemini Vision handle camera noise
		MinBrightness:           0.0, // Relaxed: let Gemini Vision handle dim lighting
		MaxBrightness:           255.0,
		EnableExifOrientation:   true,
		EnableCardCropDeskew:    false, // Disabled by default: Gemini Vision handles handheld/angled/wallet photos better without heuristic cropping
		EnableEnhancement:       true,
		CLAHEClipLimit:          2.0,
		SharpenAmount:           0.45,
		HardRejectMinSharpness:  5.0,
		HardRejectMinBrightness: 12.0,
		HardRejectMaxBrightness: 250.0,
		MaxConcurrency:          4,
		SecondPassOnConflict:    true,
	}
}
