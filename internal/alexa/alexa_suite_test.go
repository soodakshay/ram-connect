package alexa_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestAlexa(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Alexa")
}
