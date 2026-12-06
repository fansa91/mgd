package main

import (
	"reflect"
	"testing"
)

// filterIndices 是「编号与结果数不符」时的唯一决策点。
// 单选与多选的语义刻意不同，这张表把两种语义都钉死。
func TestFilterIndices(t *testing.T) {
	for _, tc := range []struct {
		name     string
		idx      []int
		upper    int
		multiple bool
		wantKeep []int
		wantDrop []int
	}{
		// 单选：全有或全无。
		{
			name: "单选全部合法", idx: []int{2}, upper: 4, multiple: false,
			wantKeep: []int{2}, wantDrop: nil,
		},
		{
			name: "单选第一个就越界 → 整批作废", idx: []int{8}, upper: 4, multiple: false,
			wantKeep: nil, wantDrop: []int{8},
		},
		{
			// 关键差异：同样输入在多选下是「尽量下」，不是「全废」。
			name: "同样的 1,2,8 在多选下保留前两个", idx: []int{1, 2, 8}, upper: 4, multiple: true,
			wantKeep: []int{1, 2}, wantDrop: []int{8},
		},
		// 多选：越界项丢弃，合法项保留。
		{
			name: "多选 1,3-5,8 在 4 条结果下保 1,3,4", idx: []int{1, 3, 4, 5, 8}, upper: 4, multiple: true,
			wantKeep: []int{1, 3, 4}, wantDrop: []int{5, 8},
		},
		{
			name: "多选全部越界 → 无保留", idx: []int{5, 6}, upper: 4, multiple: true,
			wantKeep: nil, wantDrop: []int{5, 6},
		},
		{
			name: "多选上界正好等于数量", idx: []int{4}, upper: 4, multiple: true,
			wantKeep: []int{4}, wantDrop: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keep, drop := filterIndices(tc.idx, tc.upper, tc.multiple)
			if !reflect.DeepEqual(keep, tc.wantKeep) {
				t.Errorf("kept = %v, want %v", keep, tc.wantKeep)
			}
			if !reflect.DeepEqual(drop, tc.wantDrop) {
				t.Errorf("dropped = %v, want %v", drop, tc.wantDrop)
			}
		})
	}
}

// 单选的「整批作废」用 dropped 非空表达：调用方必须能靠这一个信号
// 决定退出，而不是自己去比对 idx 与 kept 的长度。
func TestFilterIndicesSingleUsesDroppedAsSignal(t *testing.T) {
	idx := []int{3, 9}
	keep, drop := filterIndices(idx, 4, false)
	if keep != nil {
		t.Errorf("单选有越界项时 kept 应为 nil，得到 %v", keep)
	}
	if !reflect.DeepEqual(drop, idx) {
		t.Errorf("dropped 应回传整批，得到 %v", drop)
	}
}

// 多选空输入的边界：spec 没给时 idx 为空，两个输出都应为空，
// 不会因为空切片被误判成「有越界项」而打错误提示。
func TestFilterIndicesEmptyInput(t *testing.T) {
	for _, multiple := range []bool{false, true} {
		keep, drop := filterIndices(nil, 4, multiple)
		if keep != nil || drop != nil {
			t.Errorf("multiple=%v: 空输入应得 nil/nil，得到 %v/%v", multiple, keep, drop)
		}
	}
}
