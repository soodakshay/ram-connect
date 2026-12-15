package config_test

import (
	"encoding/base64"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"ram-connect/internal/config"
)

var fakeSealingKey = []byte("fake-sealing-key-of-32-bytes-ok!")

func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

var _ = Describe("Load", func() {
	It("listens everywhere, keeps state in memory and uses OpenStreetMap when nothing is set", func() {
		loaded, err := config.Load(environment(nil))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.ListenAddress).To(Equal("0.0.0.0:8080"))
		Expect(loaded.KeepsState()).To(BeFalse())
		Expect(loaded.MapTileURL).To(Equal("https://tile.openstreetmap.org/{z}/{x}/{y}.png"))
		Expect(loaded.MapUserAgent).To(HavePrefix("ram-connect/"))
	})

	It("takes the database and its sealing key", func() {
		loaded, err := config.Load(environment(map[string]string{
			"RAM_CONNECT_DATABASE_URL": "postgres://ram_remote:fake-password@127.0.0.1:5433/ram_remote",
			"RAM_CONNECT_SEALING_KEY":  base64.StdEncoding.EncodeToString(fakeSealingKey),
		}))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.KeepsState()).To(BeTrue())
		Expect(loaded.SealingKey).To(Equal(fakeSealingKey))
	})

	It("still takes the RAM_REMOTE_ names from before the rename", func() {
		loaded, err := config.Load(environment(map[string]string{
			"RAM_REMOTE_DATABASE_URL": "postgres://ram_remote:fake-password@127.0.0.1:5433/ram_remote",
			"RAM_REMOTE_SEALING_KEY":  base64.StdEncoding.EncodeToString(fakeSealingKey),
			"RAM_REMOTE_LISTEN":       "127.0.0.1:9090",
		}))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.KeepsState()).To(BeTrue())
		Expect(loaded.SealingKey).To(Equal(fakeSealingKey))
		Expect(loaded.ListenAddress).To(Equal("127.0.0.1:9090"))
	})

	It("prefers the RAM_CONNECT_ name when both are set", func() {
		loaded, err := config.Load(environment(map[string]string{
			"RAM_CONNECT_LISTEN": "127.0.0.1:9091",
			"RAM_REMOTE_LISTEN":  "127.0.0.1:9090",
		}))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.ListenAddress).To(Equal("127.0.0.1:9091"))
	})

	It("takes another address, tile server and User-Agent", func() {
		loaded, err := config.Load(environment(map[string]string{
			"RAM_CONNECT_LISTEN":         "127.0.0.1:9090",
			"RAM_CONNECT_MAP_TILE_URL":   "https://tiles.example/{z}/{x}/{y}.png",
			"RAM_CONNECT_MAP_USER_AGENT": "ram-connect-test/1.0",
		}))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.ListenAddress).To(Equal("127.0.0.1:9090"))
		Expect(loaded.MapTileURL).To(Equal("https://tiles.example/{z}/{x}/{y}.png"))
		Expect(loaded.MapUserAgent).To(Equal("ram-connect-test/1.0"))
	})

	It("lets the warm-up send nothing unless told to", func() {
		loaded, err := config.Load(environment(nil))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.WarmupSends).To(BeFalse())
	})

	It("keeps passkeys off without a public URL", func() {
		loaded, err := config.Load(environment(nil))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.PublicURL).To(BeEmpty())
	})

	It("takes a public URL and keeps only its lower-case origin with its port", func() {
		loaded, err := config.Load(environment(map[string]string{
			"RAM_CONNECT_PUBLIC_URL": "https://Ram-Connect.Example.ts.net:8443/some/path?x=1",
		}))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.PublicURL).To(Equal("https://ram-connect.example.ts.net:8443"))
	})

	It("strips a trailing dot and leaves off a port that wasn't given", func() {
		loaded, err := config.Load(environment(map[string]string{
			"RAM_CONNECT_PUBLIC_URL": "https://Ram-Connect.Example.ts.net./some/path",
		}))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.PublicURL).To(Equal("https://ram-connect.example.ts.net"))
	})

	DescribeTable("refuses a public URL that isn't an https origin",
		func(value string) {
			_, err := config.Load(environment(map[string]string{"RAM_CONNECT_PUBLIC_URL": value}))

			Expect(err).To(MatchError(config.ErrBadPublicURL))
		},
		Entry("plain http", "http://example.com"),
		Entry("no host", "https:///path"),
		Entry("not a URL", "https://example.com/%zz"),
		Entry("an IPv4 host", "https://192.0.2.10"),
		Entry("an IPv6 host", "https://[2001:db8::1]:8443"),
	)

	It("keeps receipt scanning off without a reader, and names the usual model", func() {
		loaded, err := config.Load(environment(nil))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.ReceiptReaderURL).To(BeEmpty())
		Expect(loaded.ReceiptReaderModel).To(Equal("google/gemma-4-12b"))
	})

	It("takes a receipt reader's address without its trailing slash, and another model", func() {
		loaded, err := config.Load(environment(map[string]string{
			"RAM_CONNECT_RECEIPT_READER_URL":   "http://10.0.2.2:1234/v1/",
			"RAM_CONNECT_RECEIPT_READER_MODEL": "fake/vision-model",
		}))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.ReceiptReaderURL).To(Equal("http://10.0.2.2:1234/v1"))
		Expect(loaded.ReceiptReaderModel).To(Equal("fake/vision-model"))
	})

	DescribeTable("refuses a receipt reader's address that isn't a plain http or https URL",
		func(value string) {
			_, err := config.Load(environment(map[string]string{"RAM_CONNECT_RECEIPT_READER_URL": value}))

			Expect(err).To(MatchError(config.ErrBadReceiptReaderURL))
		},
		Entry("another scheme", "ftp://10.0.2.2:1234/v1"),
		Entry("no host", "http:///v1"),
		Entry("not a URL", "http://10.0.2.2:1234/%zz"),
		Entry("a password in it", "http://fake-user:fake-password@10.0.2.2:1234/v1"),
		Entry("a query", "http://10.0.2.2:1234/v1?key=fake"),
		Entry("a fragment", "http://10.0.2.2:1234/v1#models"),
	)

	DescribeTable("lets the warm-up start the truck only for an exact on or true",
		func(value string, sends bool) {
			loaded, err := config.Load(environment(map[string]string{"RAM_CONNECT_WARMUP_SENDS": value}))

			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.WarmupSends).To(Equal(sends))
		},
		Entry("on", "on", true),
		Entry("true", "true", true),
		Entry("off", "off", false),
		Entry("a capital", "On", false),
		Entry("yes", "yes", false),
		Entry("a stray space", "on ", false),
	)

	It("ignores a sealing key without a database", func() {
		loaded, err := config.Load(environment(map[string]string{"RAM_CONNECT_SEALING_KEY": "not even base64!"}))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.SealingKey).To(BeNil())
	})

	It("needs a sealing key with a database", func() {
		_, err := config.Load(environment(map[string]string{"RAM_CONNECT_DATABASE_URL": "postgres://x"}))

		Expect(err).To(MatchError(config.ErrMissingSealingKey))
	})

	DescribeTable("refuses a sealing key that isn't 32 bytes of base64",
		func(key string) {
			_, err := config.Load(environment(map[string]string{
				"RAM_CONNECT_DATABASE_URL": "postgres://x",
				"RAM_CONNECT_SEALING_KEY":  key,
			}))

			Expect(err).To(MatchError(config.ErrBadSealingKey))
		},
		Entry("not base64", "not base64!"),
		Entry("too short", base64.StdEncoding.EncodeToString([]byte("short"))),
	)
})

var _ = Describe("Config", func() {
	It("never prints the database URL or the sealing key", func() {
		loaded := config.Config{
			ListenAddress: "0.0.0.0:8080",
			DatabaseURL:   "postgres://ram_remote:fake-db-password@127.0.0.1/ram_remote",
			SealingKey:    fakeSealingKey,
		}
		printed := strings.Join([]string{
			fmt.Sprintf("%v", loaded), fmt.Sprintf("%+v", loaded), fmt.Sprintf("%#v", loaded), fmt.Sprintf("%s", loaded),
		}, "\n")

		Expect(printed).NotTo(ContainSubstring("fake-db-password"))
		Expect(printed).NotTo(ContainSubstring("fake-sealing-key"))
		Expect(printed).To(ContainSubstring("database: true"))
	})

	It("keeps Alexa off unless a skill is named", func() {
		loaded, err := config.Load(environment(nil))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.AlexaSkillID).To(BeEmpty())
		Expect(loaded.AlexaStartPIN).To(BeEmpty())
	})

	It("takes the Alexa skill and the voice PIN for starting", func() {
		loaded, err := config.Load(environment(map[string]string{
			"RAM_CONNECT_ALEXA_SKILL_ID":  "amzn1.ask.skill.fake-0000",
			"RAM_CONNECT_ALEXA_START_PIN": "0000",
		}))

		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.AlexaSkillID).To(Equal("amzn1.ask.skill.fake-0000"))
		Expect(loaded.AlexaStartPIN).To(Equal("0000"))
	})

	It("refuses an Alexa skill ID Amazon wouldn't give", func() {
		_, err := config.Load(environment(map[string]string{"RAM_CONNECT_ALEXA_SKILL_ID": "my-skill"}))

		Expect(err).To(MatchError(config.ErrBadAlexaSkillID))
	})

	DescribeTable("refuses a voice PIN for starting that isn't four digits",
		func(value string) {
			_, err := config.Load(environment(map[string]string{"RAM_CONNECT_ALEXA_START_PIN": value}))

			Expect(err).To(MatchError(config.ErrBadAlexaStartPIN))
		},
		Entry("too short", "123"),
		Entry("not digits", "12a4"),
	)

	It("says whether Alexa is on and may start the truck, without printing the voice PIN", func() {
		printed := fmt.Sprint(config.Config{AlexaSkillID: "amzn1.ask.skill.fake-0000", AlexaStartPIN: "9876"})

		Expect(printed).To(ContainSubstring("alexa: true, alexaStarts: true"))
		Expect(printed).NotTo(ContainSubstring("9876"))
	})

	It("says whether the warm-up may start the truck", func() {
		Expect(fmt.Sprint(config.Config{WarmupSends: true})).To(ContainSubstring("WarmupSends: true"))
	})

	It("says whether receipt scanning is on without printing the reader's host", func() {
		printed := fmt.Sprint(config.Config{ReceiptReaderURL: "http://nuc.example.lan:1234/v1"})

		Expect(printed).To(ContainSubstring("receiptReader: true"))
		Expect(printed).NotTo(ContainSubstring("nuc.example.lan"))
	})

	It("says whether passkeys are on without printing their host", func() {
		printed := fmt.Sprint(config.Config{PublicURL: "https://ram-connect.example.ts.net"})

		Expect(printed).To(ContainSubstring("passkeys: true"))
		Expect(printed).NotTo(ContainSubstring("ram-connect.example.ts.net"))
	})
})
