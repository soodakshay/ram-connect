package web_test

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/web"
)

var (
	paletteBlockPattern   = regexp.MustCompile(`(?m)^\[data-palette="([a-z0-9-]+)"\]\s*\{`)
	paletteChoicePattern  = regexp.MustCompile(`\{\s*id:\s*'([^']+)',\s*name:\s*'([^']+)',\s*note:\s*'([^']+)'\s*\}`)
	defaultPalettePattern = regexp.MustCompile(`const defaultPalette = '([^']+)'`)
	declarationPattern    = regexp.MustCompile(`(?m)^\s*(--[a-z0-9-]+)\s*:\s*([^;]+);`)
	externalPattern       = regexp.MustCompile(`url\s*\(|@import|https?://`)
)

type contrastPair struct {
	foreground string
	background string
	minimum    float64
}

var contrastPairs = []contrastPair{
	{"ink", "cream", 4.5},
	{"ink", "card", 4.5},
	{"ink", "field", 4.5},
	{"muted", "cream", 4.5},
	{"muted", "card", 4.5},
	{"coral-dark", "cream", 4.5},
	{"coral-dark", "card", 4.5},
	{"on-coral", "coral", 4.5},
	{"amber-ink", "amber-soft", 4.5},
	{"amber-ink", "amber-card", 4.5},
	{"mint-ink", "mint-soft", 4.5},
	{"lavender-ink", "lavender-soft", 4.5},
	{"coral", "cream", 3},
	{"coral", "card", 3},
	{"mint-bar", "cream", 3},
	{"mint-bar", "card", 3},
	{"mint-mid", "card", 3},
}

type paletteChoice struct {
	id   string
	name string
	note string
}

var _ = Describe("The web app's themes", func() {
	var appCSS, themesCSS, settingsJS string

	BeforeEach(func() {
		appCSS = asset("app.css")
		themesCSS = asset("themes.css")
		settingsJS = asset("settings.js")
	})

	It("gives every palette the same variables as Sunrise, apart from the plate's", func() {
		expected := themeVariables(appCSS)
		Expect(expected).To(ContainElement("--theme-page-pattern"))
		Expect(expected).To(ContainElement("--theme-hero-glow"))
		Expect(expected).To(ContainElement("--theme-radius"))

		for _, theme := range paletteNames(themesCSS) {
			values := paletteProperties(themesCSS, theme)
			Expect(propertyNames(values)).To(ConsistOf(expected), theme)
		}
	})

	It("gives every theme its own texture, sky light and corner shape", func() {
		themes := paletteNames(themesCSS)
		Expect(themes).NotTo(BeEmpty())

		for _, theme := range themes {
			values := paletteProperties(themesCSS, theme)

			Expect(values["--theme-page-pattern"]).NotTo(Equal("none"), theme)
			Expect(values["--theme-hero-glow"]).NotTo(Equal("none"), theme)
			Expect(values["--theme-page-pattern"]).NotTo(MatchRegexp(`url\s*\(|https?://`), theme)
			Expect(values["--theme-hero-glow"]).NotTo(MatchRegexp(`url\s*\(|https?://`), theme)

			radius, err := strconv.Atoi(strings.TrimSuffix(values["--theme-radius"], "px"))
			Expect(err).NotTo(HaveOccurred(), theme)
			Expect(radius).To(BeNumerically(">=", 8), theme)
			Expect(radius).To(BeNumerically("<=", 32), theme)
		}
	})

	It("leaves Sunrise the plain page it was drawn with", func() {
		sunrise := paletteProperties(appCSS, "sunrise")
		Expect(sunrise["--theme-page-pattern"]).To(Equal("none"))
		Expect(sunrise["--theme-hero-glow"]).To(Equal("none"))
		Expect(sunrise["--theme-radius"]).To(Equal("22px"))
	})

	It("loads nothing from outside the app", func() {
		entries, err := web.Files.ReadDir(".")
		Expect(err).NotTo(HaveOccurred())

		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".css") {
				continue
			}
			Expect(asset(entry.Name())).NotTo(MatchRegexp(externalPattern.String()), entry.Name())
		}
	})

	It("lists every theme once, in the stylesheet's order", func() {
		themes := paletteNames(themesCSS)
		Expect(themes).NotTo(BeEmpty())

		choices := paletteChoices(settingsJS)
		Expect(choices).To(HaveLen(len(themes) + 1))
		Expect(choices[0].id).To(Equal("sunrise"))

		for index, theme := range themes {
			Expect(choices[index+1].id).To(Equal(theme))
		}
	})

	It("starts on Sunrise", func() {
		match := defaultPalettePattern.FindStringSubmatch(settingsJS)
		Expect(match).NotTo(BeNil())
		Expect(match[1]).To(Equal("sunrise"))
	})

	It("gives every palette a name and a note", func() {
		seen := map[string]bool{}
		for _, choice := range paletteChoices(settingsJS) {
			Expect(choice.name).NotTo(BeEmpty())
			Expect(choice.note).NotTo(BeEmpty())
			Expect(seen[choice.name]).To(BeFalse(), "two palettes are called %s", choice.name)
			seen[choice.name] = true
		}
	})

	// Sunrise predates the AA rule and keeps the colours the owner chose; its
	// known misses are written down in docs/HANDOFF.md.
	It("keeps every other theme at WCAG AA", func() {
		for _, theme := range paletteNames(themesCSS) {
			values := paletteProperties(themesCSS, theme)

			for _, pair := range contrastPairs {
				foregroundLight, foregroundDark := lightAndDark(values["--"+pair.foreground])
				backgroundLight, backgroundDark := lightAndDark(values["--"+pair.background])

				lightRatio := contrast(foregroundLight, backgroundLight)
				Expect(lightRatio).To(BeNumerically(">=", pair.minimum),
					"%s light: %s on %s is %.2f:1", theme, pair.foreground, pair.background, lightRatio)

				darkRatio := contrast(foregroundDark, backgroundDark)
				Expect(darkRatio).To(BeNumerically(">=", pair.minimum),
					"%s dark: %s on %s is %.2f:1", theme, pair.foreground, pair.background, darkRatio)
			}
		}
	})
})

func asset(name string) string {
	contents, err := web.Files.ReadFile(name)
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	return string(contents)
}

func paletteNames(themesCSS string) []string {
	matches := paletteBlockPattern.FindAllStringSubmatch(themesCSS, -1)
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, match[1])
	}
	return names
}

func paletteChoices(settingsJS string) []paletteChoice {
	matches := paletteChoicePattern.FindAllStringSubmatch(settingsJS, -1)
	choices := make([]paletteChoice, 0, len(matches))
	for _, match := range matches {
		choices = append(choices, paletteChoice{match[1], match[2], match[3]})
	}
	return choices
}

func paletteProperties(source, theme string) map[string]string {
	block := blockAfter(source, fmt.Sprintf(`[data-palette="%s"]`, theme))
	return declarations(block)
}

func blockAfter(source, marker string) string {
	markerAt := strings.Index(source, marker)
	ExpectWithOffset(1, markerAt).To(BeNumerically(">=", 0), "looking for %s", marker)

	openAt := strings.Index(source[markerAt:], "{")
	ExpectWithOffset(1, openAt).To(BeNumerically(">=", 0), "looking for the block after %s", marker)
	openAt += markerAt

	depth := 0
	for index := openAt; index < len(source); index++ {
		switch source[index] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return source[openAt+1 : index]
			}
		}
	}

	Fail(fmt.Sprintf("no closing brace for %s", marker))
	return ""
}

func declarations(block string) map[string]string {
	values := map[string]string{}
	for _, match := range declarationPattern.FindAllStringSubmatch(block, -1) {
		values[match[1]] = strings.TrimSpace(match[2])
	}
	return values
}

func propertyNames(values map[string]string) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	return names
}

func themeVariables(appCSS string) []string {
	sunrise := paletteProperties(appCSS, "sunrise")
	names := make([]string, 0, len(sunrise))
	for name := range sunrise {
		switch {
		case strings.HasPrefix(name, "--plate-"):
		case name == "--spring", name == "--glide", name == "--map-dark-filter", name == "--map-filter":
		default:
			names = append(names, name)
		}
	}
	return names
}

func lightAndDark(value string) (string, string) {
	const prefix = "light-dark("
	ExpectWithOffset(1, value).To(HavePrefix(prefix), "expected a light-dark() pair")
	ExpectWithOffset(1, value).To(HaveSuffix(")"))

	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(value, prefix), ")"), ",")
	ExpectWithOffset(1, parts).To(HaveLen(2))
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

func contrast(first, second string) float64 {
	firstLuminance := luminance(first)
	secondLuminance := luminance(second)

	lighter := math.Max(firstLuminance, secondLuminance)
	darker := math.Min(firstLuminance, secondLuminance)
	return (lighter + 0.05) / (darker + 0.05)
}

func luminance(colour string) float64 {
	ExpectWithOffset(1, strings.HasPrefix(colour, "#")).To(BeTrue(), "expected a hex colour, got %s", colour)

	hex := strings.TrimPrefix(colour, "#")
	if len(hex) == 3 {
		hex = hex[0:1] + hex[0:1] + hex[1:2] + hex[1:2] + hex[2:3] + hex[2:3]
	}
	ExpectWithOffset(1, len(hex)).To(Equal(6), "expected a hex colour, got %s", colour)

	channels := make([]float64, 3)
	for index := range channels {
		value, err := strconv.ParseUint(hex[index*2:index*2+2], 16, 8)
		ExpectWithOffset(1, err).NotTo(HaveOccurred(), "reading %s", colour)

		channel := float64(value) / 255
		if channel <= 0.04045 {
			channels[index] = channel / 12.92
		} else {
			channels[index] = math.Pow((channel+0.055)/1.055, 2.4)
		}
	}

	return 0.2126*channels[0] + 0.7152*channels[1] + 0.0722*channels[2]
}
