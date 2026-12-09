package uconnect_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestUconnect(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Uconnect Suite")
}
