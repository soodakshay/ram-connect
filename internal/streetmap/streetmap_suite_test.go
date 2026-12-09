package streetmap_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestStreetmap(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Streetmap Suite")
}
