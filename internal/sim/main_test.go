package sim_test

import (
	"testing"

	"github.com/sentania/vcenter-api-simulator/internal/leaktest"
)

// TestMain fails the package's tests if one of them leaves a simulated
// vCenter's files in the temporary directory.
func TestMain(m *testing.M) { leaktest.Main(m) }
