package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// passkeyStore is what both stores do with passkeys, so the same specs run
// on each.
type passkeyStore interface {
	SavePasskey(ctx context.Context, passkey Passkey) error
	PasskeysForDevice(ctx context.Context, deviceHash []byte) ([]Passkey, error)
	UpdatePasskeyUse(ctx context.Context, credentialID []byte, signCount uint32, usedAt time.Time) error
	DeletePasskey(ctx context.Context, credentialID, deviceHash []byte) error
	DeletePasskeysForDevice(ctx context.Context, deviceHash []byte) error
}

func fakePasskeyCredential(credentialID []byte, signCount uint32) []byte {
	return []byte(fmt.Sprintf(`{"id":%q,"authenticator":{"signCount":%d}}`,
		base64.RawURLEncoding.EncodeToString(credentialID), signCount))
}

func fakePasskey(credentialID, deviceHash []byte, name string, createdAt time.Time) Passkey {
	return Passkey{
		CredentialID: credentialID,
		DeviceHash:   deviceHash,
		Name:         name,
		Credential:   fakePasskeyCredential(credentialID, 1),
		CreatedAt:    createdAt,
	}
}

func describePasskeys(name string, open func(ctx context.Context) passkeyStore) bool {
	return Describe(name+" passkeys", func() {
		var (
			passkeys passkeyStore
			ctx      context.Context
			now      time.Time
		)
		firstDevice := []byte("fake-device-hash-first--!")
		secondDevice := []byte("fake-device-hash-second-!")
		firstID := []byte("fake-credential-id-first")
		secondID := []byte("fake-credential-id-second")

		BeforeEach(func() {
			ctx = context.Background()
			now = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
			passkeys = open(ctx)
		})

		list := func(deviceHash []byte) []Passkey {
			found, err := passkeys.PasskeysForDevice(ctx, deviceHash)
			Expect(err).NotTo(HaveOccurred())
			return found
		}

		It("has no passkeys before one is saved", func() {
			Expect(list(firstDevice)).To(BeEmpty())
		})

		It("saves a passkey and lists it for its device", func() {
			saved := fakePasskey(firstID, firstDevice, "This device", now)
			Expect(passkeys.SavePasskey(ctx, saved)).To(Succeed())

			found := list(firstDevice)
			Expect(found).To(HaveLen(1))
			Expect(found[0].CredentialID).To(Equal(saved.CredentialID))
			Expect(found[0].DeviceHash).To(Equal(saved.DeviceHash))
			Expect(found[0].Name).To(Equal(saved.Name))
			Expect(found[0].CreatedAt).To(BeTemporally("==", saved.CreatedAt))
			Expect(found[0].LastUsedAt).To(BeNil())
			Expect(string(found[0].Credential)).To(MatchJSON(saved.Credential))
		})

		It("lists credentials oldest first, in a steady order when made at once", func() {
			thirdID := []byte("fake-credential-id-third")
			Expect(passkeys.SavePasskey(ctx, fakePasskey(secondID, firstDevice, "Second", now))).To(Succeed())
			Expect(passkeys.SavePasskey(ctx, fakePasskey(firstID, firstDevice, "First", now))).To(Succeed())
			Expect(passkeys.SavePasskey(ctx, fakePasskey(thirdID, firstDevice, "Third", now.Add(time.Hour)))).To(Succeed())

			found := list(firstDevice)
			Expect(found).To(HaveLen(3))
			Expect(found[0].CredentialID).To(Equal(firstID))
			Expect(found[1].CredentialID).To(Equal(secondID))
			Expect(found[2].CredentialID).To(Equal(thirdID))
		})

		It("keeps each device's passkeys apart", func() {
			Expect(passkeys.SavePasskey(ctx, fakePasskey(firstID, firstDevice, "This device", now))).To(Succeed())
			Expect(passkeys.SavePasskey(ctx, fakePasskey(secondID, secondDevice, "That device", now))).To(Succeed())

			Expect(list(firstDevice)).To(HaveLen(1))
			Expect(list(firstDevice)[0].CredentialID).To(Equal(firstID))
			Expect(list(secondDevice)).To(HaveLen(1))
			Expect(list(secondDevice)[0].CredentialID).To(Equal(secondID))
		})

		It("re-saves for the same device without moving when it was made or last used", func() {
			Expect(passkeys.SavePasskey(ctx, fakePasskey(firstID, firstDevice, "This device", now))).To(Succeed())
			usedAt := now.Add(time.Hour)
			Expect(passkeys.UpdatePasskeyUse(ctx, firstID, 3, usedAt)).To(Succeed())

			replacement := fakePasskey(firstID, firstDevice, "Renamed device", now.Add(2*time.Hour))
			Expect(passkeys.SavePasskey(ctx, replacement)).To(Succeed())

			found := list(firstDevice)
			Expect(found).To(HaveLen(1))
			Expect(found[0].Name).To(Equal("Renamed device"))
			Expect(found[0].CreatedAt).To(BeTemporally("==", now))
			Expect(found[0].LastUsedAt).NotTo(BeNil())
			Expect(*found[0].LastUsedAt).To(BeTemporally("==", usedAt))
			Expect(string(found[0].Credential)).To(MatchJSON(replacement.Credential))
		})

		It("won't move a credential to another device", func() {
			Expect(passkeys.SavePasskey(ctx, fakePasskey(firstID, firstDevice, "This device", now))).To(Succeed())

			Expect(passkeys.SavePasskey(ctx, fakePasskey(firstID, secondDevice, "That device", now))).
				To(MatchError(ErrPasskeyDevice))

			Expect(list(firstDevice)).To(HaveLen(1))
			Expect(list(firstDevice)[0].DeviceHash).To(Equal(firstDevice))
			Expect(list(secondDevice)).To(BeEmpty())
		})

		It("keeps the newest sign count and when it was last used", func() {
			Expect(passkeys.SavePasskey(ctx, fakePasskey(firstID, firstDevice, "This device", now))).To(Succeed())
			usedAt := now.Add(2 * time.Hour)

			Expect(passkeys.UpdatePasskeyUse(ctx, firstID, 7, usedAt)).To(Succeed())

			found := list(firstDevice)
			Expect(found).To(HaveLen(1))
			Expect(found[0].LastUsedAt).NotTo(BeNil())
			Expect(*found[0].LastUsedAt).To(BeTemporally("==", usedAt))
			var credential struct {
				Authenticator struct {
					SignCount uint32 `json:"signCount"`
				} `json:"authenticator"`
			}
			Expect(json.Unmarshal(found[0].Credential, &credential)).To(Succeed())
			Expect(credential.Authenticator.SignCount).To(Equal(uint32(7)))
		})

		It("adds a sign count to a credential that had none", func() {
			passkey := fakePasskey(firstID, firstDevice, "This device", now)
			passkey.Credential = []byte(`{"id":"fake-credential-id-first"}`)
			Expect(passkeys.SavePasskey(ctx, passkey)).To(Succeed())

			Expect(passkeys.UpdatePasskeyUse(ctx, firstID, 5, now)).To(Succeed())

			var credential struct {
				Authenticator struct {
					SignCount uint32 `json:"signCount"`
				} `json:"authenticator"`
			}
			Expect(json.Unmarshal(list(firstDevice)[0].Credential, &credential)).To(Succeed())
			Expect(credential.Authenticator.SignCount).To(Equal(uint32(5)))
		})

		It("noting use of an unknown credential changes nothing", func() {
			Expect(passkeys.UpdatePasskeyUse(ctx, firstID, 7, now)).To(Succeed())

			Expect(list(firstDevice)).To(BeEmpty())
		})

		It("deletes only the device's own passkey", func() {
			Expect(passkeys.SavePasskey(ctx, fakePasskey(firstID, firstDevice, "This device", now))).To(Succeed())
			Expect(passkeys.SavePasskey(ctx, fakePasskey(secondID, secondDevice, "That device", now))).To(Succeed())

			Expect(passkeys.DeletePasskey(ctx, firstID, secondDevice)).To(Succeed())
			Expect(list(firstDevice)).To(HaveLen(1))

			Expect(passkeys.DeletePasskey(ctx, firstID, firstDevice)).To(Succeed())
			Expect(list(firstDevice)).To(BeEmpty())
			Expect(list(secondDevice)).To(HaveLen(1))

			Expect(passkeys.DeletePasskey(ctx, firstID, firstDevice)).To(Succeed())
		})

		It("forgets every passkey a device registered, leaving other devices' alone", func() {
			thirdID := []byte("fake-credential-id-third")
			Expect(passkeys.SavePasskey(ctx, fakePasskey(firstID, firstDevice, "This device", now))).To(Succeed())
			Expect(passkeys.SavePasskey(ctx, fakePasskey(thirdID, firstDevice, "This device too", now))).To(Succeed())
			Expect(passkeys.SavePasskey(ctx, fakePasskey(secondID, secondDevice, "That device", now))).To(Succeed())

			Expect(passkeys.DeletePasskeysForDevice(ctx, firstDevice)).To(Succeed())

			Expect(list(firstDevice)).To(BeEmpty())
			Expect(list(secondDevice)).To(HaveLen(1))
		})

		It("doesn't let a change to a listed passkey reach back into the store", func() {
			saved := fakePasskey(firstID, firstDevice, "This device", now)
			usedAt := now.Add(time.Hour)
			saved.LastUsedAt = &usedAt
			Expect(passkeys.SavePasskey(ctx, saved)).To(Succeed())

			read := list(firstDevice)[0]
			read.CredentialID[0] = 'X'
			read.DeviceHash[0] = 'X'
			read.Credential[0] = 'X'
			*read.LastUsedAt = usedAt.Add(time.Hour)

			found := list(firstDevice)
			Expect(found).To(HaveLen(1))
			Expect(found[0].CredentialID).To(Equal(saved.CredentialID))
			Expect(found[0].DeviceHash).To(Equal(saved.DeviceHash))
			Expect(found[0].Name).To(Equal(saved.Name))
			Expect(found[0].CreatedAt).To(BeTemporally("==", saved.CreatedAt))
			Expect(found[0].LastUsedAt).NotTo(BeNil())
			Expect(*found[0].LastUsedAt).To(BeTemporally("==", usedAt))
			Expect(string(found[0].Credential)).To(MatchJSON(saved.Credential))
		})
	})
}

var _ = describePasskeys("Memory", func(context.Context) passkeyStore {
	return NewMemory()
})

var _ = describePasskeys("Postgres", func(ctx context.Context) passkeyStore {
	return openEmptyPostgres(ctx)
})

var _ = Describe("Memory passkeys", func() {
	It("works on a zero value store", func() {
		ctx := context.Background()
		memory := &Memory{}

		Expect(memory.SavePasskey(ctx, fakePasskey([]byte("fake-credential-id"), []byte("fake-device-hash"), "This device", time.Now()))).To(Succeed())
		found, err := memory.PasskeysForDevice(ctx, []byte("fake-device-hash"))
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(HaveLen(1))
	})

	It("says when a saved credential isn't JSON it can update", func() {
		ctx := context.Background()
		memory := NewMemory()
		Expect(memory.SavePasskey(ctx, Passkey{
			CredentialID: []byte("fake-credential-id"),
			DeviceHash:   []byte("fake-device-hash"),
			Credential:   []byte("not json"),
		})).To(Succeed())

		Expect(memory.UpdatePasskeyUse(ctx, []byte("fake-credential-id"), 2, time.Now())).
			To(MatchError(ContainSubstring("updating the passkey's sign count")))
	})
})

var _ = Describe("Postgres passkeys when the database has gone away", func() {
	It("says what it was doing", func() {
		ctx := context.Background()
		postgres := openEmptyPostgres(ctx)
		postgres.Close()

		saveErr := postgres.SavePasskey(ctx, fakePasskey([]byte("fake-credential-id"), []byte("fake-device-hash"), "This device", time.Now()))
		_, readErr := postgres.PasskeysForDevice(ctx, []byte("fake-device-hash"))
		useErr := postgres.UpdatePasskeyUse(ctx, []byte("fake-credential-id"), 1, time.Now())
		deleteErr := postgres.DeletePasskey(ctx, []byte("fake-credential-id"), []byte("fake-device-hash"))
		forgetDeviceErr := postgres.DeletePasskeysForDevice(ctx, []byte("fake-device-hash"))

		Expect(saveErr).To(MatchError(ContainSubstring("saving a passkey")))
		Expect(readErr).To(MatchError(ContainSubstring("reading the device's passkeys")))
		Expect(useErr).To(MatchError(ContainSubstring("noting the passkey's use")))
		Expect(deleteErr).To(MatchError(ContainSubstring("forgetting the passkey")))
		Expect(forgetDeviceErr).To(MatchError(ContainSubstring("forgetting the device's passkeys")))
		Expect(saveErr).To(MatchError(ErrUnavailable))
		Expect(readErr).To(MatchError(ErrUnavailable))
		Expect(useErr).To(MatchError(ErrUnavailable))
		Expect(deleteErr).To(MatchError(ErrUnavailable))
		Expect(forgetDeviceErr).To(MatchError(ErrUnavailable))
	})
})
