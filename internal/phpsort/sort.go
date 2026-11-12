// Package phpsort ports PHP's array sort algorithm, so comparators that do not define a consistent
// order still sort exactly as PHP's usort does.
package phpsort

// Usort is PHP 8's usort: zend_sort (hybrid insertion sort and quicksort) where a comparator result of
// 0 falls back to the elements' original order.
func Usort[T any](s []T, cmp func(a, b T) int) {
	if len(s) < 2 {
		return
	}
	order := make([]int, len(s))
	for i := range order {
		order[i] = i
	}
	z := zsort[T]{s: s, order: order, cmp: cmp}
	z.sort(0, len(s))
}

type zsort[T any] struct {
	s     []T
	order []int
	cmp   func(a, b T) int
}

// gt is "cmp(a, b) > 0" with PHP's stable fallback for ties.
func (z *zsort[T]) gt(a, b int) bool {
	if r := z.cmp(z.s[a], z.s[b]); r != 0 {
		return r > 0
	}
	return z.order[a] > z.order[b]
}

func (z *zsort[T]) swap(a, b int) {
	z.s[a], z.s[b] = z.s[b], z.s[a]
	z.order[a], z.order[b] = z.order[b], z.order[a]
}

func (z *zsort[T]) sort2(a, b int) {
	if z.gt(a, b) {
		z.swap(a, b)
	}
}

func (z *zsort[T]) sort3(a, b, c int) {
	if !z.gt(a, b) {
		if !z.gt(b, c) {
			return
		}
		z.swap(b, c)
		if z.gt(a, b) {
			z.swap(a, b)
		}
		return
	}
	if !z.gt(c, b) {
		z.swap(a, c)
		return
	}
	z.swap(a, b)
	if z.gt(b, c) {
		z.swap(b, c)
	}
}

func (z *zsort[T]) sort4(a, b, c, d int) {
	z.sort3(a, b, c)
	if z.gt(c, d) {
		z.swap(c, d)
		if z.gt(b, c) {
			z.swap(b, c)
			if z.gt(a, b) {
				z.swap(a, b)
			}
		}
	}
}

func (z *zsort[T]) sort5(a, b, c, d, e int) {
	z.sort4(a, b, c, d)
	if z.gt(d, e) {
		z.swap(d, e)
		if z.gt(c, d) {
			z.swap(c, d)
			if z.gt(b, c) {
				z.swap(b, c)
				if z.gt(a, b) {
					z.swap(a, b)
				}
			}
		}
	}
}

// insertSort is zend_insert_sort on s[start:start+n].
func (z *zsort[T]) insertSort(start, n int) {
	switch n {
	case 0, 1:
		return
	case 2:
		z.sort2(start, start+1)
		return
	case 3:
		z.sort3(start, start+1, start+2)
		return
	case 4:
		z.sort4(start, start+1, start+2, start+3)
		return
	case 5:
		z.sort5(start, start+1, start+2, start+3, start+4)
		return
	}
	end := start + n
	sentry := start + 6
	for i := start + 1; i < sentry; i++ {
		j := i - 1
		if !z.gt(j, i) {
			continue
		}
		for j != start {
			j--
			if !z.gt(j, i) {
				j++
				break
			}
		}
		for k := i; k > j; k-- {
			z.swap(k, k-1)
		}
	}
	for i := sentry; i < end; i++ {
		j := i - 1
		if !z.gt(j, i) {
			continue
		}
		for {
			j -= 2
			if !z.gt(j, i) {
				j++
				if !z.gt(j, i) {
					j++
				}
				break
			}
			if j == start {
				break
			}
			if j == start+1 {
				j--
				if z.gt(i, j) {
					j++
				}
				break
			}
		}
		for k := i; k > j; k-- {
			z.swap(k, k-1)
		}
	}
}

// sort is zend_sort on s[start:start+n].
func (z *zsort[T]) sort(start, n int) {
	for {
		if n <= 16 {
			z.insertSort(start, n)
			return
		}
		end := start + n
		offset := n >> 1
		pivot := start + offset
		if n>>10 != 0 {
			delta := offset >> 1
			z.sort5(start, start+delta, pivot, pivot+delta, end-1)
		} else {
			z.sort3(start, pivot, end-1)
		}
		z.swap(start+1, pivot)
		pivot = start + 1
		i := pivot + 1
		j := end - 1
	partition:
		for {
			for z.gt(pivot, i) {
				i++
				if i == j {
					break partition
				}
			}
			j--
			if j == i {
				break
			}
			for z.gt(j, pivot) {
				j--
				if j == i {
					break partition
				}
			}
			z.swap(i, j)
			i++
			if i == j {
				break
			}
		}
		z.swap(pivot, i-1)
		if (i-1)-start < end-i {
			z.sort(start, i-start-1)
			start, n = i, end-i
		} else {
			z.sort(i, end-i)
			n = i - start - 1
		}
	}
}
