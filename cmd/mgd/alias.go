package main

import (
	"flag"
	"fmt"
	"strconv"
	"strings"
)

// aliasValue 是一个支持别名的 flag 值。
//
// Go 的 flag 包原生不支持 `-x` 和 `-long` 指向同一个变量，
// 这里用一个自定义 flag.Value 同时注册长短两个名字：写哪个都改同一个目标。
// specAliasValue 让 indexSpec 也能享受"一个 flag.Value 注册多个名字"的待遇，
// 并把"这个参数被显式指定过"写进 set 表（配置文件不再覆盖它）。
type specAliasValue struct {
	spec  *indexSpec
	set   *map[string]bool
	names []string
}

func (s *specAliasValue) String() string { return s.spec.String() }

func (s *specAliasValue) Set(v string) error {
	if err := s.spec.Set(v); err != nil {
		return err
	}
	if s.set != nil {
		for _, n := range s.names {
			(*s.set)[n] = true
		}
	}
	return nil
}

type aliasValue struct {
	target  *string
	boolVal *bool
	intVal  *int
	// set 记录是否被显式指定过（用于「命令行 > 配置文件」优先级）。
	set *map[string]bool
	// names 是这个值注册的所有名字（长名 + 所有别名）。
	names []string
}

func (a *aliasValue) String() string {
	if a.boolVal != nil {
		return strconv.FormatBool(*a.boolVal)
	}
	if a.intVal != nil {
		return strconv.Itoa(*a.intVal)
	}
	return *a.target
}

func (a *aliasValue) Set(v string) error {
	if a.boolVal != nil {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return err
		}
		*a.boolVal = b
	} else if a.intVal != nil {
		n, err := strconv.Atoi(v)
		if err != nil {
			return err
		}
		*a.intVal = n
	} else {
		*a.target = v
	}
	// 标记所有别名都被显式指定了，这样配置文件不会覆盖命令行。
	if a.set != nil {
		for _, n := range a.names {
			(*a.set)[n] = true
		}
	}
	return nil
}

func (a *aliasValue) IsBoolFlag() bool { return a.boolVal != nil }

// flagSet 是本程序用来注册带别名的 flag 的集合。
type flagSet struct {
	fs  *flag.FlagSet
	set map[string]bool
}

// StringVar 注册一个字符串参数，names[0] 是长名，其余是别名。
func (f *flagSet) StringVar(p *string, def string, usage string, names ...string) {
	*p = def
	if len(names) == 0 {
		return
	}
	v := &aliasValue{target: p, set: &f.set, names: names}
	registerAlias(names[0], names[1:])
	for _, n := range names {
		f.fs.Var(v, n, usage)
	}
}

// BoolVar 注册一个布尔参数，names[0] 是长名，其余是别名。
func (f *flagSet) BoolVar(p *bool, def bool, usage string, names ...string) {
	*p = def
	if len(names) == 0 {
		return
	}
	v := &aliasValue{boolVal: p, set: &f.set, names: names}
	registerAlias(names[0], names[1:])
	for _, n := range names {
		f.fs.Var(v, n, usage)
	}
}

// IntVar 注册一个整数参数，names[0] 是长名，其余是别名。
func (f *flagSet) IntVar(p *int, def int, usage string, names ...string) {
	*p = def
	if len(names) == 0 {
		return
	}
	v := &aliasValue{intVal: p, set: &f.set, names: names}
	registerAlias(names[0], names[1:])
	for _, n := range names {
		f.fs.Var(v, n, usage)
	}
}

// SpecVar 注册一个"只存字符串、延迟解析"的 flag 值。
//
// 用于 -index 这类需要"命令行优先于配置文件"多源合并的参数：Set 只记录
// 原始字符串，真正的解析与校验推迟到两个来源都确定之后，这样配置文件里
// 写坏的值不会在解析阶段就把进程卡死。names[0] 是长名，其余是别名。
func (f *flagSet) SpecVar(p *indexSpec, usage string, names ...string) {
	if len(names) == 0 {
		return
	}
	v := &specAliasValue{spec: p, set: &f.set, names: names}
	registerAlias(names[0], names[1:])
	for _, n := range names {
		f.fs.Var(v, n, usage)
	}
}

// programName 是帮助信息里的程序名。
const programName = "mgd"

// Usage 打印带别名的帮助信息。
func (f *flagSet) Usage() {
	fmt.Fprintf(f.fs.Output(), "用法: %s [参数]\n\n参数（长名 / 简写）:\n", programName)
	f.fs.VisitAll(func(fl *flag.Flag) {
		// 别名不单独列，在长名的用法里统一展示。
		if !strings.HasPrefix(fl.Name, "-") && fl.Usage != "" && isAlias(fl.Name) {
			return
		}
		line := fmt.Sprintf("  -%s", fl.Name)
		for _, a := range aliasesOf(fl.Name) {
			line += fmt.Sprintf(", -%s", a)
		}
		line += fmt.Sprintf("  %s", fl.Usage)
		if fl.DefValue != "" && fl.DefValue != "false" && fl.DefValue != "0" {
			line += fmt.Sprintf(" (默认 %s)", fl.DefValue)
		}
		fmt.Fprintln(f.fs.Output(), line)
	})
}

// aliasMap 记录长名 -> 别名列表。
var aliasMap = map[string][]string{}

// registerAlias 记录某个长名的别名列表。
func registerAlias(long string, aliases []string) {
	if len(aliases) > 0 {
		aliasMap[long] = aliases
	}
}

// isAlias 判断某个名字是否为别名。
func isAlias(name string) bool {
	for _, aliases := range aliasMap {
		for _, a := range aliases {
			if a == name {
				return true
			}
		}
	}
	return false
}

// aliasesOf 返回某个长名的别名列表。
func aliasesOf(name string) []string {
	return aliasMap[name]
}
