package phonebook

import "strings"

func lookupInternational(raw string) (Info, bool) {
	trimmed := strings.TrimSpace(raw)
	digits := keepDigits(trimmed)
	if digits == "" {
		return Info{}, false
	}

	var intlDigits string
	switch {
	case strings.HasPrefix(trimmed, "+") && !strings.HasPrefix(trimmed, "+86"):
		intlDigits = digits
	case strings.HasPrefix(digits, "00") && !strings.HasPrefix(digits, "0086") && len(digits) > 4:
		intlDigits = digits[2:]
	default:
		return Info{}, false
	}

	for l := 3; l >= 1; l-- {
		if len(intlDigits) < l {
			continue
		}
		if region, ok := internationalCodes[intlDigits[:l]]; ok {
			return Info{
				Number:   raw,
				Region:   region,
				Shape:    "international",
				Category: "国际/境外来电",
				Risk:     "international",
				Source:   "rule",
				Tag:      region + " · 国际/境外号码",
				Verdict:  "国际/境外号码",
			}, true
		}
	}

	return Info{
		Number:   raw,
		Region:   "境外号码",
		Shape:    "international",
		Category: "国际/境外来电",
		Risk:     "international",
		Source:   "rule",
		Tag:      "国际/境外号码",
		Verdict:  "国际/境外号码",
	}, true
}

func lookupRule(raw, key string) (Info, bool) {
	if isMobileKey(key) {
		return lookupMobileRule(raw, key)
	}

	if strings.HasPrefix(key, "95") && len(key) >= 8 {
		return Info{
			Number:   raw,
			Name:     "95外呼号段",
			Category: "疑似营销/催收",
			Risk:     "telemarketing",
			Source:   "rule",
		}, true
	}

	if strings.HasPrefix(key, "400") && len(key) == 10 {
		return Info{
			Number:   raw,
			Name:     "400企业热线",
			Category: "企业客服",
			Risk:     "service",
			Source:   "rule",
		}, true
	}

	if strings.HasPrefix(key, "800") && len(key) == 10 {
		return Info{
			Number:   raw,
			Name:     "800免费热线",
			Category: "企业客服",
			Risk:     "service",
			Source:   "rule",
		}, true
	}

	if strings.HasPrefix(key, "106") && len(key) >= 7 {
		return Info{
			Number:   raw,
			Name:     "106短信通道",
			Category: "短信服务号",
			Risk:     "service",
			Source:   "rule",
		}, true
	}

	if region, ok := lookupDomesticAreaCode(key); ok {
		return Info{
			Number:   raw,
			Region:   region,
			Category: "固定电话",
			Source:   "rule",
		}, true
	}

	return Info{}, false
}

func isMobileKey(key string) bool {
	return len(key) == 11 && strings.HasPrefix(key, "1") && key[1] >= '3' && key[1] <= '9'
}

func lookupMobileRule(raw, key string) (Info, bool) {
	prefix := key[:3]
	if _, ok := virtualMobilePrefixes[prefix]; ok {
		return Info{
			Number:   raw,
			Carrier:  "虚拟运营商",
			Category: "虚拟号段(注意营销/骚扰风险)",
			Risk:     "virtual",
			Source:   "rule",
		}, true
	}
	if carrier, ok := mobileCarriers[prefix]; ok {
		return Info{
			Number:   raw,
			Carrier:  carrier,
			Category: "手机号码",
			Source:   "rule",
		}, true
	}
	return Info{}, false
}

func lookupDomesticAreaCode(key string) (string, bool) {
	if !strings.HasPrefix(key, "0") || len(key) < 10 || len(key) > 12 {
		return "", false
	}
	if len(key) >= 3 {
		if region, ok := areaCodes3[key[:3]]; ok {
			return region, true
		}
	}
	if len(key) >= 4 {
		if region, ok := areaCodes4[key[:4]]; ok {
			return region, true
		}
	}
	return "", false
}

var virtualMobilePrefixes = map[string]struct{}{
	"162": {},
	"165": {},
	"167": {},
	"170": {},
	"171": {},
}

var mobileCarriers = map[string]string{
	// 中国移动
	"134": "中国移动", "135": "中国移动", "136": "中国移动", "137": "中国移动",
	"138": "中国移动", "139": "中国移动", "147": "中国移动", "148": "中国移动",
	"150": "中国移动", "151": "中国移动", "152": "中国移动", "157": "中国移动",
	"158": "中国移动", "159": "中国移动", "172": "中国移动", "178": "中国移动",
	"182": "中国移动", "183": "中国移动", "184": "中国移动", "187": "中国移动",
	"188": "中国移动", "195": "中国移动", "197": "中国移动", "198": "中国移动",

	// 中国联通
	"130": "中国联通", "131": "中国联通", "132": "中国联通", "145": "中国联通",
	"146": "中国联通", "155": "中国联通", "156": "中国联通", "166": "中国联通",
	"175": "中国联通", "176": "中国联通", "185": "中国联通", "186": "中国联通",
	"196": "中国联通",

	// 中国电信
	"133": "中国电信", "149": "中国电信", "153": "中国电信", "173": "中国电信",
	"177": "中国电信", "180": "中国电信", "181": "中国电信", "189": "中国电信",
	"190": "中国电信", "191": "中国电信", "193": "中国电信", "199": "中国电信",

	// 中国广电
	"192": "中国广电",
}

var internationalCodes = map[string]string{
	"1":   "美国/加拿大",
	"7":   "俄罗斯/哈萨克斯坦",
	"20":  "埃及",
	"27":  "南非",
	"30":  "希腊",
	"31":  "荷兰",
	"32":  "比利时",
	"33":  "法国",
	"34":  "西班牙",
	"39":  "意大利",
	"41":  "瑞士",
	"43":  "奥地利",
	"44":  "英国",
	"45":  "丹麦",
	"46":  "瑞典",
	"47":  "挪威",
	"48":  "波兰",
	"49":  "德国",
	"52":  "墨西哥",
	"55":  "巴西",
	"60":  "马来西亚",
	"61":  "澳大利亚",
	"62":  "印度尼西亚",
	"63":  "菲律宾",
	"64":  "新西兰",
	"65":  "新加坡",
	"66":  "泰国",
	"81":  "日本",
	"82":  "韩国",
	"84":  "越南",
	"91":  "印度",
	"92":  "巴基斯坦",
	"351": "葡萄牙",
	"353": "爱尔兰",
	"358": "芬兰",
	"380": "乌克兰",
	"852": "中国香港",
	"853": "中国澳门",
	"886": "中国台湾",
	"971": "阿联酋",
}

var areaCodes3 = map[string]string{
	"010": "北京",
	"020": "广州",
	"021": "上海",
	"022": "天津",
	"023": "重庆",
	"024": "沈阳",
	"025": "南京",
	"027": "武汉",
	"028": "成都",
	"029": "西安",
}

var areaCodes4 = map[string]string{
	"0311": "石家庄", "0312": "保定", "0313": "张家口", "0315": "唐山", "0316": "廊坊",
	"0351": "太原", "0371": "郑州", "0379": "洛阳",
	"0411": "大连", "0431": "长春", "0451": "哈尔滨", "0471": "呼和浩特",
	"0510": "无锡", "0511": "镇江", "0512": "苏州", "0513": "南通", "0514": "扬州",
	"0515": "盐城", "0516": "徐州", "0517": "淮安", "0519": "常州",
	"0531": "济南", "0532": "青岛", "0535": "烟台", "0536": "潍坊", "0539": "临沂",
	"0551": "合肥", "0553": "芜湖",
	"0571": "杭州", "0572": "湖州", "0573": "嘉兴", "0574": "宁波", "0575": "绍兴",
	"0576": "台州", "0577": "温州", "0579": "金华",
	"0591": "福州", "0592": "厦门", "0595": "泉州",
	"0731": "长沙", "0751": "韶关", "0752": "惠州", "0753": "梅州", "0754": "汕头",
	"0755": "深圳", "0756": "珠海", "0757": "佛山", "0758": "肇庆", "0759": "湛江",
	"0760": "中山", "0769": "东莞", "0771": "南宁", "0791": "南昌",
	"0851": "贵阳", "0871": "昆明", "0891": "拉萨", "0898": "海口",
	"0931": "兰州", "0951": "银川", "0971": "西宁", "0991": "乌鲁木齐",
}
