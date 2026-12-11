package store

import (
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestStore(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Store Suite")
}

// testDatabaseURL points at a real Postgres the suite starts, from
// binaries embedded-postgres downloads once and caches.
var testDatabaseURL string

var _ = BeforeSuite(func() {
	port := freePort()
	runtimeDirectory, err := os.MkdirTemp("", "ram-connect-postgres-")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(os.RemoveAll, runtimeDirectory)

	database := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Version(embeddedpostgres.V17).
		Port(port).
		Username("ram_remote").
		Password("fake-test-password").
		Database("ram_remote_test").
		RuntimePath(runtimeDirectory).
		StartTimeout(2 * time.Minute).
		Logger(GinkgoWriter))
	Expect(database.Start()).To(Succeed())
	DeferCleanup(database.Stop)

	testDatabaseURL = fmt.Sprintf("postgres://ram_remote:fake-test-password@127.0.0.1:%d/ram_remote_test?sslmode=disable", port)
})

func freePort() uint32 {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	defer listener.Close()
	return uint32(listener.Addr().(*net.TCPAddr).Port)
}
