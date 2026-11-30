package server

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shiceai/agy2api/internal/store"
)

// 账号标签：只用来筛选、批量勾选和备注，不影响调度，改了也不用重新加载号池。

// tagMax 是一个标签的最大字数。
const tagMax = 20

// normalizeTags 校验并规范化标签：去首尾空白、去掉空的，不分大小写去重（保留先出现的写法），每个最多 tagMax 个字、
// 不含控制字符；最多 store.AccountTagsMax 个。
func normalizeTags(raw []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, t := range raw {
		t = strings.TrimSpace(t)
		if t == "" || seen[strings.ToLower(t)] {
			continue
		}
		if utf8.RuneCountInString(t) > tagMax {
			return nil, fmt.Errorf("标签最多 %d 个字：%s", tagMax, t)
		}
		if strings.IndexFunc(t, unicode.IsControl) >= 0 {
			return nil, errors.New("标签不能含控制字符")
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
	}
	if len(out) > store.AccountTagsMax {
		return nil, errTooManyTags
	}
	return out, nil
}

// errTooManyTags 是标签超过上限时返回给管理端的原因。
var errTooManyTags = fmt.Errorf("一个账号最多 %d 个标签", store.AccountTagsMax)
