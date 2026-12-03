package cluster

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAdditionDistribution(t *testing.T) {
	amounts := []int{0, 0, 0}
	unlimited := []int{0, 0, 0}

	distribution, err := additionDistribution(amounts[:1], unlimited[:1], 8)
	assert.NoError(t, err)
	assert.Equal(t, 8, distribution[0])

	amounts[0] = 1
	amounts[1] = 5

	distribution, err = additionDistribution(amounts[:2], unlimited[:2], 8)
	assert.NoError(t, err)
	assert.Equal(t, 6, distribution[0])
	assert.Equal(t, 2, distribution[1])

	_, err = additionDistribution([]int{}, []int{}, 12)
	assert.Error(t, err)

	_, err = additionDistribution([]int{1}, []int{}, 12)
	assert.Error(t, err)

	t.Run("respects capacities", func(t *testing.T) {
		distribution, err := additionDistribution([]int{1, 5, 0}, []int{3, 10, 0}, 20)
		assert.NoError(t, err)
		assert.Equal(t, 2, distribution[0])
		assert.Equal(t, map[int]int{0: 2, 1: 5, 2: 13}, distribution)

		distribution, err = additionDistribution([]int{3, 4}, []int{4, 4}, 5)
		assert.NoError(t, err)
		assert.Equal(t, map[int]int{0: 1}, distribution)

		distribution, err = additionDistribution([]int{4, 4}, []int{4, 4}, 5)
		assert.NoError(t, err)
		assert.Empty(t, distribution)
	})
}

func TestDeletionDistribution(t *testing.T) {
	amounts := []int{0, 0, 0}

	distribution, err := deletionDistribution(amounts[:1], 8)
	assert.NoError(t, err)
	assert.Equal(t, 0, distribution[0])

	amounts[0] = 3
	amounts[1] = 9

	distribution, err = deletionDistribution(amounts, 8)
	assert.NoError(t, err)
	assert.Equal(t, 1, distribution[0])
	assert.Equal(t, 7, distribution[1])
	assert.Equal(t, 0, distribution[2])

	_, err = deletionDistribution([]int{}, 12)
	assert.Error(t, err)
}
