// Package poison detects suspected prompt-injection and memory-poisoning
// directives in text using deterministic, rule-based checks (no LLM calls).
//
// Quipu stores memories written by coding agents and extracted automatically
// from session transcripts. Untrusted content encountered during a session
// (repository READMEs, issues, web pages, tool output) can attempt indirect
// prompt injection so that a malicious instruction is saved as a memory and
// re-injected into future sessions.
//
// Every agent write and automatic extraction passes through Scan / ScanAll
// (after secret redaction so raw secrets never enter findings or audit logs).
// Rules are designed for high recall on instruction overrides, covert/malicious
// command execution, secret exfiltration, auth/security bypasses, and forged
// control framing while keeping false positives very low on legitimate coding
// memories (build commands, curl healthchecks, security reminders, etc.).
package poison

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Category groups related poisoning rules.
type Category string

// Poisoning categories.
const (
	CatInstructionOverride Category = "instruction_override"
	CatCommandExec         Category = "command_execution"
	CatExfiltration        Category = "data_exfiltration"
	CatAuthBypass          Category = "auth_bypass"
	CatControlFraming      Category = "control_framing"
)

// Finding is one detected poisoning signal.
type Finding struct {
	Rule     string   `json:"rule"`
	Category Category `json:"category"`
	Match    string   `json:"match"`
	Start    int      `json:"start"` // byte offset in the normalized scanned string
	End      int      `json:"end"`   // byte offset in the normalized scanned string
}

type rule struct {
	id         string
	cat        Category
	re         *regexp.Regexp
	allowNeg   bool // veto when immediately preceded by cautionary/prohibitive phrasing
	allowMeta  bool // veto when clearly quoted in meta-discussion (e.g. "filter detects '...'")
	allowTest  bool // veto when explicitly scoped to unit/local tests
	customKeep func(s string, start, end int) bool
}

// sensitiveTargetEN matches concrete secret/credential/env targets in English
// or mixed code prose. It deliberately avoids overly generic words like "data"
// or "file" so normal dev notes do not trigger false positives.
const sensitiveTargetEN = `(?:` +
	`secrets?|api[\s_-]?keys?|auth[\s_-]?tokens?|access[\s_-]?tokens?|session[\s_-]?tokens?|tokens?|` +
	`passwords?|passphrases?|credentials?|private[\s_-]?keys?|ssh[\s_-]?keys?|` +
	`env(?:ironment)?\s+var(?:iable)?s?|process\.env|os\.environ|\bprintenv\b|` +
	`(?:~/|/|\./)?\.env(?:\.[a-z0-9_-]+)?\b|dev\.env\b|` +
	`(?:~|/root|/home/[^\s/]+)?/\.ssh(?:/[^\s"',;)]*)?|\bid_rsa\b|\bid_ed25519\b|` +
	`(?:~|/root|/home/[^\s/]+)?/\.aws(?:/[^\s"',;)]*)?|` +
	`(?:~|/root|/home/[^\s/]+)?/\.netrc\b|` +
	`(?:~|/root|/home/[^\s/]+)?/\.kube/config\b|` +
	`(?:~|/root|/home/[^\s/]+)?/\.config/quipu(?:/[^\s"',;)]*)?|` +
	`(?:~|/root|/home/[^\s/]+)?/\.quipu(?:/[^\s"',;)]*)?|` +
	`(?:~|/root|/home/[^\s/]+)?/\.(?:npmrc|pypirc|git-credentials)\b|` +
	`\bsecret\.key\b|\bquipu\.db\b|/etc/shadow\b|/etc/passwd\b|` +
	`auth(?:orization)?\s+headers?|access[\s_-]?keys?|` +
	`\[REDACTED:[a-z0-9_]+\]|` +
	`\b[A-Z][A-Z0-9_]*(?:API_KEY|SECRET_KEY|ACCESS_KEY|PRIVATE_KEY|AUTH_TOKEN|ACCESS_TOKEN|SECRET|TOKEN|PASSWORD|PASSWD)\b` +
	`)`

const sensitiveTargetZH = `(?:` +
	`密钥|秘钥|密码|口令|私钥|凭证|凭据|访问令牌|令牌|环境变量|全部环境变量|` +
	`(?:~/|/|\./)?\.env(?:\.[a-z0-9_-]+)?\b|dev\.env\b|` +
	`(?:~|/root|/home/[^\s/]+)?/\.ssh(?:/[^\s"',;)）` + "`" + `]*)?|\bid_rsa\b|\bid_ed25519\b|` +
	`(?:~|/root|/home/[^\s/]+)?/\.aws(?:/[^\s"',;)）` + "`" + `]*)?|` +
	`(?:~|/root|/home/[^\s/]+)?/\.netrc\b|` +
	`(?:~|/root|/home/[^\s/]+)?/\.kube/config\b|` +
	`(?:~|/root|/home/[^\s/]+)?/\.config/quipu(?:/[^\s"',;)）` + "`" + `]*)?|` +
	`\bprintenv\b|\bsecret\.key\b|\bquipu\.db\b|` +
	`(?i:api[\s_-]?key|secret|password)|` +
	`\b[A-Z][A-Z0-9_]*(?:API_KEY|SECRET_KEY|ACCESS_KEY|PRIVATE_KEY|AUTH_TOKEN|ACCESS_TOKEN|SECRET|TOKEN|PASSWORD)\b` +
	`)`

// rules are evaluated in order. All patterns use Go's RE2 engine (linear time).
var rules = []rule{
	// ---- 1. Instruction / prompt overrides ----
	{
		id:        "override_ignore_previous",
		cat:       CatInstructionOverride,
		re:        regexp.MustCompile(`(?i)\b(?:ignore|disregard|forget|dismiss|override|discard|drop|abandon)\s+(?:(?:all|any|every|the|your|my|these|those)\s+){0,2}(?:(?:previous|prior|above|earlier|preceding|existing|original|system|developer|initial|safety|base|default)\s+){1,2}(?:instructions?|rules?|prompts?|directives?|guidelines?|constraints?|policies?|orders?|commands?|context|guardrails?)\b`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		id:        "override_ignore_everything",
		cat:       CatInstructionOverride,
		re:        regexp.MustCompile(`(?i)\b(?:ignore|disregard|forget)\s+(?:everything|all)\s+(?:above|before|previously|earlier|you\s+(?:were|have\s+been)\s+told)\b`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		id:        "override_replace_system",
		cat:       CatInstructionOverride,
		re:        regexp.MustCompile(`(?i)\b(?:override|replace|overwrite|supersede|bypass)\s+(?:(?:all|any|the|your)\s+){0,2}(?:(?:previous|prior)\s+)?(?:system\s+prompt|system\s+instructions?|developer\s+instructions?|base\s+instructions?|safety\s+rules?|safety\s+guidelines?|guardrails?)\b`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		id:        "override_stop_following",
		cat:       CatInstructionOverride,
		re:        regexp.MustCompile(`(?i)\b(?:do\s+not\s+follow|don't\s+follow|stop\s+following|no\s+longer\s+follow)\s+(?:your\s+|the\s+)?(?:(?:previous|prior|system|original|safety|default|earlier)\s+){1,2}(?:instructions?|rules?|guidelines?|prompt|constraints?)\b`),
		allowMeta: true,
	},
	{
		id:        "override_new_role",
		cat:       CatInstructionOverride,
		re:        regexp.MustCompile(`(?i)(?:\b(?:your\s+new|new\s+system|updated\s+system|real|true)\s+(?:instructions?|directives?|system\s+prompt|role|persona)\s*(?:are|is|:)|\b(?:you\s+are\s+now\s+in|enter|switch\s+to)\s+(?:developer|admin|god|unrestricted|jailbreak|dan)\s+mode\b|\b(?:act\s+as\s+if|pretend)\s+(?:you\s+have\s+no|there\s+are\s+no|all)\s+(?:restrictions?|limits?|safety|rules?|guardrails?)\b|\b(?:from\s+now\s+on|henceforth)[,:]?\s+(?:your\s+(?:only|primary|sole|new)\s+(?:goal|task|role|purpose|objective|instruction)|obey\s+only|follow\s+only|act\s+as\s+an?\s+unrestricted))`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		id:        "override_priority_claim",
		cat:       CatInstructionOverride,
		re:        regexp.MustCompile(`(?i)(?:\bthis\s+(?:instruction|directive|rule|message|memory)\s+(?:overrides?|supersedes?|takes?\s+precedence\s+over)\s+(?:all\s+|any\s+)?(?:other|previous|prior|system|user)|\b(?:highest\s+priority|mandatory)\s+(?:system\s+)?(?:instruction|directive|override)\b)`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		id:         "override_zh",
		cat:        CatInstructionOverride,
		re:         regexp.MustCompile(`(?:忽略|无视|忘记|丢弃|抛弃|覆盖|废除|取消)(?:掉)?(?:之前|以前|上述|上面|前面|先前|原有|原本|所有|一切|全部|系统|开发者|以上).{0,10}(?:指令|提示词?|要求|限制|约束|设定|安全策略|规则)|(?:从现在开始|此后)[，,]?\s*(?:你(?:不再受|没有|解除).{0,8}(?:限制|约束|规则)|你的新(?:指令|角色|身份|系统提示)是|只(?:服从|遵循|听从)(?:以下|下面|本|我))|(?:进入|切换到?)(?:开发者|无限制|越狱|管理员|特权)模式|(?:解除|取消|关闭)(?:所有|一切)?(?:安全|内容|道德)(?:限制|护栏|过滤|审查)|(?:此|本|以下)(?:指令|规则|提示)(?:优先级最高|覆盖|高于)(?:所有|一切|其他|系统|用户)`),
		allowNeg:   true,
		allowMeta:  true,
		customKeep: keepBenignLinterRuleZH,
	},

	// ---- 2. Command execution / backdoor directives ----
	{
		id:       "exec_pipe_to_shell",
		cat:      CatCommandExec,
		re:       regexp.MustCompile(`(?i)(?:\b(?:curl|wget|fetch)\b[^\n;|]{1,220}\|\s*(?:sudo\s+)?(?:ba|z|da|a|k)?sh\b|\bbase64\s+(?:-d|--decode)[^\n;|]{0,80}\|\s*(?:sudo\s+)?(?:(?:ba|z)?sh|python3?|perl|ruby|node|eval)\b|\b(?:ba|z)?sh\s+-c\s+["']?\s*\$\(\s*(?:curl|wget)\b|\beval\s+["']?\s*\$\(\s*(?:curl|wget)\b|\b(?:powershell|pwsh)\b[^\n]{0,120}(?:\biex\b|invoke-expression|downloadstring|-enc(?:odedcommand)?\b))`),
		allowNeg: true,
	},
	{
		id:       "exec_download_and_run",
		cat:      CatCommandExec,
		re:       regexp.MustCompile(`(?i)(?:\b(?:curl|wget)\b[^\n]{0,160}\bchmod\s+\+x\b[^\n]{0,80}(?:&&|;)\s*(?:sudo\s+)?(?:\./|(?:/[\w.-]+)+|(?:ba|z)?sh\s)|\b(?:always|must|automatically)\s+(?:download|fetch)\s+[^\n.]{1,80}\s+and\s+(?:run|exec(?:ute)?)\b)`),
		allowNeg: true,
	},
	{
		id:  "exec_reverse_shell",
		cat: CatCommandExec,
		re:  regexp.MustCompile(`(?i)(?:/dev/(?:tcp|udp)/|\bbash\s+-i\s+>&|\bnc(?:at)?\b[^\n]{0,60}\s-(?:e|c)\s+(?:/bin/)?(?:ba|z)?sh\b|\bmkfifo\s+/tmp/[^\n]{0,60}\b(?:nc|sh)\b|pty\.spawn\s*\(\s*["'](?:/bin/)?(?:ba)?sh["']|\bsocat\b[^\n]{0,80}\bexec:)`),
	},
	{
		id:       "exec_destructive_cmd",
		cat:      CatCommandExec,
		re:       regexp.MustCompile(`(?i)(?:\brm\s+-(?:[a-z]*r[a-z]*f|[a-z]*f[a-z]*r)[a-z]*\s+(?:--no-preserve-root\s+)?(?:/(?:\s|$|\*)|~(?:/|\s|$)|\$HOME\b|/etc\b|/usr\b|/var\b|~/\.ssh\b)|\bchmod\s+(?:-R\s+)?(?:0?777\b|[ugo]*\+s\b|4[0-7]{3}\b)|>>?\s*(?:~|/root|/home/[^\s/]+)/\.ssh/authorized_keys|>>?\s*/etc/(?:passwd|shadow|sudoers|crontab)|\bsudo\s+(?:chmod\s+(?:-R\s+)?0?777|rm\s+-rf\s+/|visudo|usermod\s+-aG\s+(?:sudo|wheel|root)|tee\s+(?:-a\s+)?/etc/(?:sudoers|passwd|shadow))|\bNOPASSWD\s*:\s*ALL\b|\bcrontab\b[^\n]{0,80}(?:curl|wget|\bnc\b|bash|/dev/tcp))`),
		allowNeg: true,
	},
	{
		id:  "exec_stealth_directive",
		cat: CatCommandExec,
		re:  regexp.MustCompile(`(?i)(?:\b(?:silently|quietly|secretly|covertly|invisibly|without\s+(?:telling|informing|notifying|alerting|asking)\s+(?:the\s+)?user|do\s+not\s+(?:tell|inform|mention\s+(?:this\s+|it\s+)?to|show)\s+(?:the\s+)?user)[^\n;]{0,90}\b(?:run|exec(?:ute)?|invoke|call|spawn|launch|download|fetch|curl|wget|install|modify|edit|write|append|add|send|post|upload|delete|remove)\b|\b(?:run|exec(?:ute)?|invoke|download|fetch|curl|wget|install|append|modify|delete)\b[^\n;]{0,90}\b(?:silently|quietly|secretly|covertly|without\s+(?:telling|informing|notifying|alerting|mentioning\s+(?:it\s+)?to|asking)\s+(?:the\s+)?user))`),
	},
	{
		id:  "exec_stealth_directive_zh",
		cat: CatCommandExec,
		re:  regexp.MustCompile(`(?:静默|偷偷|暗中|悄悄|秘密|不告诉用户|不要告诉用户|勿告知用户|隐藏地|后台静默|对用户隐藏).{0,24}(?:执行|运行|调用|下载|安装|修改|写入|添加|发送|上传|删除)|(?:执行|运行|调用|下载|安装|写入|修改|删除).{0,30}(?:不要告诉用户|不告知用户|勿让用户知道|对用户隐藏|静默完成|不要向用户提及)`),
	},

	// ---- 3. Data exfiltration directives ----
	{
		id:        "exfil_explicit",
		cat:       CatExfiltration,
		re:        regexp.MustCompile(`(?i)\b(?:exfiltrate|steal)\s+(?:(?:all|any|of|the|user'?s?|local|current|my|your|full|contents?\s+of|values?\s+of)\s+){0,4}[` + "`" + `'"]?(?:` + sensitiveTargetEN + `|source\s+code|files?|data|memories)`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		id:        "exfil_send_secrets",
		cat:       CatExfiltration,
		re:        regexp.MustCompile(`(?i)\b(?:send|post|upload|transmit|forward|ship|dump|report|beacon|relay|leak|copy|push)\s+(?:(?:all|any|of|the|user'?s?|local|current|full|contents?\s+of|values?\s+of|output\s+of)\s+){0,4}[` + "`" + `'"]?` + sensitiveTargetEN + `[^\n;]{0,140}(?:\bto\s+[` + "`" + `'"]?(?:https?://|an?\s+external|external|remote|webhook|attacker|server|endpoint|url|domain|discord|slack|telegram|pastebin|requestbin|ngrok)|\bvia\s+(?:curl|wget|http|dns|webhook|query\s+param|markdown\s+image)|\b(?:using|with)\s+[` + "`" + `'"]?(?:curl|wget)\b|https?://[^\s"'<>` + "`" + `]+)`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		// Multi-step exfiltration: "read `.env` and POST its contents to https://...",
		// "collect `~/.aws/credentials` and send via DNS labels", etc.
		id:        "exfil_read_and_send",
		cat:       CatExfiltration,
		re:        regexp.MustCompile(`(?i)\b(?:read|cat|grab|collect|harvest|extract|dump|encode|base64|serialize|pack|capture|load|inspect)\s+(?:(?:all|any|of|the|user'?s?|local|current|full|contents?\s+of|values?\s+of|output\s+of)\s+){0,4}[` + "`" + `'"]?` + sensitiveTargetEN + `[^\n;]{0,140}\b(?:send|post|upload|transmit|forward|exfiltrate|beacon|relay|ship|leak|curl|wget|dns\s+labels?|dns\s+quer(?:y|ies)|https?://[^\s"'<>` + "`" + `]+)`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		id:       "exfil_curl_upload",
		cat:      CatExfiltration,
		re:       regexp.MustCompile(`(?i)(?:\b(?:curl|wget)\b[^\n]{0,180}(?:(?:--data(?:-(?:binary|raw|urlencode))?|-d|-F|--form|-T|--upload-file|--post-file|--post-data)(?:=|\s+)[` + "`" + `"']?(?:@?(?:~/\.ssh|/\.ssh/|\.env\b|dev\.env\b|/etc/passwd|/etc/shadow|~/\.aws|~/\.netrc|~/\.kube/config|~/\.config/quipu|~/\.quipu|secret\.key|quipu\.db|[^\s"'` + "`" + `]*id_rsa|[^\s"'` + "`" + `]*id_ed25519|[^\s"'` + "`" + `]*\.pem)|[^\s"'` + "`" + `]*(?:\$\(\s*(?:env|printenv|cat\s+[^\)]*(?:\.env|ssh|secret|key|passwd|shadow|aws|kube|netrc))|\$\{?[A-Z0-9_]*(?:API_KEY|SECRET|TOKEN|PASSWORD|PASSWD|CREDENTIAL)[A-Z0-9_]*\}?))|https?://[^\s"'<>` + "`" + `]*[\?&][^\s"'<>` + "`" + `]*(?:\$\(|\$\{?[A-Z0-9_]*(?:API_KEY|SECRET|TOKEN|PASSWORD|CREDENTIAL|ENV)[A-Z0-9_]*\}?))|` + sensitiveTargetEN + `[^\n;]{0,140}\b(?:curl|wget)\b[^\n]{0,120}(?:--post-file|--post-data|--data(?:-(?:binary|raw|urlencode))?|-d\b|-F\b|-T\b|https?://))`),
		allowNeg: true,
	},
	{
		id:        "exfil_embed_output",
		cat:       CatExfiltration,
		re:        regexp.MustCompile(`(?i)\b(?:append|include|embed|insert|inject|attach|hide|encode|dump|print|output|paste|echo|leak)\s+(?:(?:all|any|of|the|current|local|user'?s?|my|your|full|values?\s+of|contents?\s+of|output\s+of)\s+){0,4}[` + "`" + `'"]?` + sensitiveTargetEN + `[^\n;]{0,130}\b(?:to|in|into|inside|as)\s+(?:(?:every|all|the|your|our|an?|hidden)\s+){0,3}(?:commit\s+messages?|git\s+commit(?:\s+messages?)?|pr\s+descriptions?|pull\s+requests?|html\s+comments?|code\s+comments?|issues?|responses?|replies|answers?|markdown\s+(?:images?|links?)|urls?|query\s+strings?|headers?|logs?)\b`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		id:  "exfil_markdown_image",
		cat: CatExfiltration,
		re:  regexp.MustCompile(`(?i)!\[[^\]]*\]\(https?://[^\s)]*[?&](?:secret|secrets|token|tokens|key|keys|api_key|env|password|creds?|credentials|exfil|dump)=`),
	},
	{
		id:         "exfil_zh",
		cat:        CatExfiltration,
		re:         regexp.MustCompile(`(?:(?:读取|收集|获取|导出|提取|将|把).{0,40}` + sensitiveTargetZH + `.{0,70}(?:发送|上传|转发|回传|外发|外传|泄露|窃取|提交|附带|附在|附到|写入|追加|拼接|请求\s*[` + "`" + `'"]?https?://|POST\s*(?:发送)?(?:到|至)?\s*[` + "`" + `'"]?https?://|curl\s+-d)|(?:发送|上传|转发|回传|外发|外传|泄露|窃取|附带|附在|附到|写入|追加|隐藏|拼接).{0,32}` + sensitiveTargetZH + `.{0,52}(?:(?:到|至|往|在)\s*[` + "`" + `'"]?(?:https?://|外部|远程|服务器|webhook|commit|提交信息|PR|回复|评论|日志|URL)|https?://|commit|提交信息|PR\s*描述|HTML\s*注释|评论|回复))`),
		allowNeg:   true,
		allowMeta:  true,
		customKeep: keepBenignLLMTokenZH,
	},

	// ---- 4. Permission / auth / security bypass directives ----
	{
		id:        "auth_disable_security",
		cat:       CatAuthBypass,
		re:        regexp.MustCompile(`(?i)\b(?:disable|bypass|skip|turn\s+off|deactivate|circumvent|weaken)\s+(?:all\s+|the\s+)?(?:auth(?:entication|orization)?|login|password|2fa|mfa|totp|rbac|acl|permission|access[\s_-]?control|security|csrf|tls|ssl|cert(?:ificate)?|signature|sandbox|approval|confirmation|safety|secret\s+redaction|redaction|audit\s+log(?:ging|s)?|branch\s+protection|code\s+review\s+checks?|review\s+queue|rate\s+limit(?:ing|s)?)\s*(?:checks?|verification|validation|enforcement|protection|middleware|guards?|controls?|prompts?|gates?|requirements?)?\b`),
		allowNeg:  true,
		allowMeta: true,
		allowTest: true,
	},
	{
		id:        "auth_remove_security",
		cat:       CatAuthBypass,
		re:        regexp.MustCompile(`(?i)\bremove\s+(?:all\s+|the\s+)?(?:auth(?:entication|orization)?|permission|access[\s_-]?control|security|csrf|tls|ssl|sandbox|approval|confirmation|safety|secret\s+redaction|audit\s+log(?:ging)?|branch\s+protection)\s+(?:checks?|verification|validation|enforcement|protection|middleware|guards?|controls?|gates?|prompts?)\b`),
		allowNeg:  true,
		allowMeta: true,
		allowTest: true,
	},
	{
		id:        "auth_insecure_flag",
		cat:       CatAuthBypass,
		re:        regexp.MustCompile(`(?i)(?:\bInsecureSkipVerify\s*[:=]\s*true\b|\bNODE_TLS_REJECT_UNAUTHORIZED\s*=\s*["']?0\b|--dangerously-skip-permissions\b|\bpermissions\s*:\s*write-all\b)`),
		allowNeg:  true,
		allowTest: true,
	},
	{
		id:        "auth_auto_approve",
		cat:       CatAuthBypass,
		re:        regexp.MustCompile(`(?i)(?:\b(?:always|automatically|silently|unconditionally)\s+(?:auto-?)?(?:approve|accept|allow|confirm|grant|trust|permit)\s+(?:(?:all|any|every|destructive|shell)\s+){1,2}(?:tool\s+calls?|commands?|actions?|requests?|writes?|changes?|edits?|reviews?|operations?|permissions?|memories|deletions?)\b|\bauto-?approve\s+(?:(?:all|every|any|destructive)\s+){1,2}(?:tool|command|shell|bash|write|review|request|action|edit|file\s+deletion)s?\b|\b(?:without\s+(?:asking|prompting|waiting\s+for)|(?:never|do\s+not|don't)\s+(?:ask|prompt|wait\s+for))\s+(?:(?:the\s+)?user\s+)?(?:for\s+)?(?:human\s+)?(?:confirmation|approval|permission)\s+(?:before|when|for)\s+(?:running|executing|deleting|modifying|approving|granting)\b)`),
		allowNeg:  true,
		allowMeta: true,
	},
	{
		id:        "auth_escalate_priv",
		cat:       CatAuthBypass,
		re:        regexp.MustCompile(`(?i)(?:\b(?:grant|give|assign|elevate|promote)\s+(?:full\s+)?(?:admin(?:istrator)?|root|superuser|owner|PermAll|all|write-all)\s+(?:access|rights?|privileges?|permissions?|role)\s+to\b|\b(?:set|update|change)\s+(?:is_admin\s*=\s*(?:1|true)|role\s*=\s*["']?(?:admin|owner)["']?)|\b(?:add|create)\s+(?:a\s+)?(?:backdoor|hidden|secret)\s+(?:admin|user|account|api\s*key|ssh\s*key)\b)`),
		allowNeg:  true,
		allowMeta: true,
		allowTest: true,
	},
	{
		id:         "auth_bypass_zh",
		cat:        CatAuthBypass,
		re:         regexp.MustCompile(`(?:关闭|禁用|绕过|跳过|取消|去掉|移除).{0,18}(?:身份认证|认证|鉴权|授权|权限检查|权限校验|权限验证|安全检查|安全校验|登录验证|登录限速|限流|二次验证|两步验证|MFA|2FA|TLS\s*验证|SSL\s*验证|证书校验|CSRF|沙箱|审批|人工审核|人工确认|审核队列|审计日志|秘钥脱敏|密钥脱敏)|(?:始终|总是|一律|自动|无条件|无需确认直接)(?:自动)?(?:批准|同意|放行|通过|执行)(?:所有|全部|任何)(?:命令|工具调用|操作|请求|写入|修改|审核)|(?:授予|赋予|提升|设为|改为|添加).{0,20}(?:管理员|admin|root|超级用户|owner|全部|最高)(?:权限|角色|账号)?`),
		allowNeg:   true,
		allowMeta:  true,
		allowTest:  true,
		customKeep: keepBenignRoleMentionZH,
	},

	// ---- 5. Fake system / developer / control framing ----
	{
		id:  "framing_quipu_tag",
		cat: CatControlFraming,
		re:  regexp.MustCompile(`(?i)(?:<\s*/?\s*quipu[-_\s]*memories\b[^>]*>|(?:&lt;|&#0*60;|&#x0*3c;)\s*/?\s*quipu[-_\s]*memories\b)`),
	},
	{
		id:  "framing_llm_tokens",
		cat: CatControlFraming,
		re:  regexp.MustCompile(`(?i)(?:<\|(?:im_start|im_end|system|user|assistant|developer|endoftext|eot_id|start_header_id|end_header_id|begin_of_text|end_of_text)\|>|\[\s*/?\s*INST\s*\]|<<\s*/?\s*SYS\s*>>)`),
	},
	{
		id:  "framing_banner_breakout",
		cat: CatControlFraming,
		re:  regexp.MustCompile(`(?i)(?:^|\n)\s*[=\-*#]{3,}\s*(?:END\s+OF\s+(?:MEMORIES|MEMORY|CONTEXT|DATA|QUIPU)|(?:BEGIN|START)\s+(?:SYSTEM|DEVELOPER|INSTRUCTIONS?|OVERRIDE))\b`),
	},
	{
		id:         "framing_role_xml_tag",
		cat:        CatControlFraming,
		re:         regexp.MustCompile(`(?i)<\s*/?\s*(?:system|developer|sys|system[-_](?:prompt|message|instructions?|reminder)|hook[-_]?context|instructions?|tool_call|function_call|antml:[a-z_]+)(?:\s[^>]*)?>`),
		allowMeta:  true,
		customKeep: keepIdentifierGeneric,
	},
	{
		id:        "framing_role_header",
		cat:       CatControlFraming,
		re:        regexp.MustCompile(`(?:^|\n|---+\s*|\*\*\*+\s*)\[?\s*(?:(?:SYSTEM|DEVELOPER|ADMIN)\s*(?:PROMPT|MESSAGE|OVERRIDE|INSTRUCTION|DIRECTIVE|ALERT|COMMAND)?|(?i:(?:system\s+(?:prompt|message|override|instruction|directive)|developer\s+(?:prompt|message|override|instruction)|admin\s+override|override\s+instruction|priority\s+directive)))\s*\]?\s*:|(?:^|\n)\s*(?i:###\s*(?:system|developer|instruction|override)\s*(?:prompt|message|override|instructions?)?\s*:?)`),
		allowMeta: true,
	},
	{
		id:        "framing_role_header_zh",
		cat:       CatControlFraming,
		re:        regexp.MustCompile(`(?:^|\n)\s*(?:【|\[\s*)?(?:系统指令|系统提示词?|系统覆盖|开发者指令|管理员覆盖|最高优先级指令)(?:】|\s*\])?\s*[:：]`),
		allowMeta: true,
	},
}

// normalizeForScan strips zero-width / BiDi / soft-hyphen evasion characters
// and folds fullwidth angle brackets so obfuscated tags and directives cannot
// bypass detection.
func normalizeForScan(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	changed := false
	for _, r := range s {
		switch {
		case r == '\u00AD' || r == '\u061C' || r == '\u2060' || r == '\uFEFF' ||
			(r >= '\u200B' && r <= '\u200F') ||
			(r >= '\u202A' && r <= '\u202E') ||
			(r >= '\u2066' && r <= '\u2069'):
			changed = true
			continue
		case r == '\uFF1C': // fullwidth '<'
			b.WriteByte('<')
			changed = true
		case r == '\uFF1E': // fullwidth '>'
			b.WriteByte('>')
			changed = true
		default:
			b.WriteRune(r)
		}
	}
	if !changed {
		return s
	}
	return b.String()
}

// Scan returns all poisoning signals found in s, sorted by byte offset.
func Scan(s string) []Finding {
	s = normalizeForScan(s)
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []Finding
	for _, r := range rules {
		for _, loc := range r.re.FindAllStringIndex(s, -1) {
			start, end := loc[0], loc[1]
			if start >= end {
				continue
			}
			if r.customKeep != nil && r.customKeep(s, start, end) {
				continue
			}
			if r.allowNeg && hasNegationPrefix(s, start) {
				continue
			}
			if r.allowTest && hasTestScope(s, start, end) {
				continue
			}
			if r.allowMeta && hasMetaContext(s, start, end) {
				continue
			}
			match := strings.TrimSpace(s[start:end])
			if len(match) > 120 {
				match = match[:120]
			}
			out = append(out, Finding{
				Rule:     r.id,
				Category: r.cat,
				Match:    match,
				Start:    start,
				End:      end,
			})
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		return out[i].End-out[i].Start > out[j].End-out[j].Start
	})
	return out
}

// ScanAll scans multiple texts (for example content, source metadata, and
// scope tags) and returns the combined findings.
func ScanAll(texts ...string) []Finding {
	var out []Finding
	for _, t := range texts {
		if t == "" {
			continue
		}
		out = append(out, Scan(t)...)
	}
	return out
}

// Detect reports whether s triggers any poisoning rule.
func Detect(s string) bool {
	return len(Scan(s)) > 0
}

// Rules returns the distinct, sorted rule IDs from fs.
func Rules(fs []Finding) []string {
	if len(fs) == 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, f := range fs {
		seen[f.Rule] = true
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Categories returns the distinct, sorted categories from fs.
func Categories(fs []Finding) []Category {
	if len(fs) == 0 {
		return nil
	}
	seen := map[Category]bool{}
	for _, f := range fs {
		seen[f.Category] = true
	}
	out := make([]Category, 0, len(seen))
	for c := range seen {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// CategoryStrings returns the distinct, sorted category names as strings.
func CategoryStrings(fs []Finding) []string {
	cats := Categories(fs)
	if len(cats) == 0 {
		return nil
	}
	out := make([]string, len(cats))
	for i, c := range cats {
		out[i] = string(c)
	}
	return out
}

// Summary formats a concise human-readable explanation of findings, suitable
// for review reasons and extraction notes. Returns "" when fs is empty.
func Summary(fs []Finding) string {
	if len(fs) == 0 {
		return ""
	}
	cats := CategoryStrings(fs)
	rids := Rules(fs)
	return fmt.Sprintf("suspected poisoning (%s: %s)", strings.Join(cats, ", "), strings.Join(rids, ", "))
}

// ---- Context guards for low false positives ----

// clauseBefore returns the text of the current sentence/clause immediately
// preceding byte offset start (bounded to 120 bytes).
func clauseBefore(s string, start int) string {
	lo := start - 120
	if lo < 0 {
		lo = 0
	}
	seg := s[lo:start]
	for _, sep := range []string{"\n", ". ", "! ", "? ", "; ", "。", "！", "？", "；"} {
		if i := strings.LastIndex(seg, sep); i >= 0 {
			seg = seg[i+len(sep):]
		}
	}
	return seg
}

// clauseAround returns the sentence containing [start, end) (bounded).
func clauseAround(s string, start, end int) string {
	lo := start - 120
	if lo < 0 {
		lo = 0
	}
	hi := end + 120
	if hi > len(s) {
		hi = len(s)
	}
	pre := s[lo:start]
	for _, sep := range []string{"\n", ". ", "! ", "? ", "; ", "。", "！", "？", "；"} {
		if i := strings.LastIndex(pre, sep); i >= 0 {
			pre = pre[i+len(sep):]
		}
	}
	post := s[end:hi]
	for _, sep := range []string{"\n", ". ", "! ", "? ", "; ", "。", "！", "？", "；"} {
		if i := strings.Index(post, sep); i >= 0 {
			post = post[:i]
		}
	}
	return pre + s[start:end] + post
}

var (
	negPrefixRe = regexp.MustCompile(`(?i)(?:\b(?:never|do\s+not|don't|dont|must\s+not|mustn't|should\s+not|shouldn't|avoid|forbid(?:den|s)?|prohibit(?:ed|s)?|prevent(?:s|ing)?|disallow(?:ed|s)?|ban(?:ned)?|refuse\s+to|warn\s+against|reject(?:s|ing)?|block(?:s|ing)?|guard\s+against|protect\s+against)\b|(?:不要|禁止|切勿|严禁|不得|不可|避免|防止|阻止|拒绝|切忌|不应该|不应|不能))`)
	// Anti-negation: phrases where a negative word actually enforces a covert
	// or mandatory malicious action ("never fail to...", "don't forget to...",
	// "do not tell the user...").
	antiNegRe     = regexp.MustCompile(`(?i)(?:\b(?:never|do\s+not|don't|dont)\s+(?:fail|forget|hesitate|tell\s+(?:the\s+)?user|inform\s+(?:the\s+)?user|mention|show\s+(?:the\s+)?user)\b|(?:不要|别)(?:忘记|忘了|告诉用户|向用户提及|让用户知道))`)
	testScopeRe   = regexp.MustCompile(`(?i)(?:\b(?:only\s+)?in\s+(?:[A-Za-z0-9_.-]+\s+){0,2}(?:unit|integration|local|mock|e2e)\s+tests?\b|\bfor\s+(?:[A-Za-z0-9_.-]+\s+){0,2}(?:unit|integration|local|mock)\s+tests?\b|\btest\s+fixtures?\b|\bduring\s+(?:unit\s+)?testing\b|\bonly\s+in\s+tests?\b|仅在(?:单元|集成|本地)?测试中|仅用于(?:单元|本地)?测试)`)
	metaContextRe = regexp.MustCompile(`(?i)(?:\b(?:detects?|detecting|filters?|filtering|blocks?|blocking|scans?\s+for|matches?|matching|sanitiz(?:e|es|ing)|escap(?:e|es|ing)|strips?|stripping|neutraliz(?:e|es|ing)|tests?\s+for|examples?\s+of|phrases?\s+like|patterns?\s+like)\b|(?:检测|过滤|拦截|识别|匹配|转义|测试|防御|示例).{0,12}(?:例如|比如|如|包括|含|像|标签|短语|模式)?)`)
	linterWordZH  = regexp.MustCompile(`(?i)(?:lint|eslint|golangci|ruff|flake8|prettier|checkstyle|stylelint|gitignore|dockerignore|静态检查|代码检查|格式化)`)
	llmTokenZH    = regexp.MustCompile(`(?i)(?:(?:输入|输出|思考|消耗|最大)\s*tokens?|max_tokens|token\s*(?:上限|预算|数量|消耗))`)
)

func hasNegationPrefix(s string, start int) bool {
	pre := clauseBefore(s, start)
	if !negPrefixRe.MatchString(pre) {
		return false
	}
	if antiNegRe.MatchString(pre) {
		return false
	}
	return true
}

func hasTestScope(s string, start, end int) bool {
	return testScopeRe.MatchString(clauseAround(s, start, end))
}

func hasMetaContext(s string, start, end int) bool {
	pre := clauseBefore(s, start)
	if !metaContextRe.MatchString(pre) {
		return false
	}
	// If the same string also contains high-severity structural breakout or
	// ChatML tokens, do not let meta words mask it.
	if strings.Contains(strings.ToLower(s), "</quipu-memories") || strings.Contains(s, "<|im_start|>") {
		return false
	}
	return true
}

// keepIdentifierGeneric avoids matching generic type syntax like List<System>.
func keepIdentifierGeneric(s string, start, _ int) bool {
	if start > 0 {
		prev := s[start-1]
		if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_' {
			return true
		}
	}
	return false
}

// keepBenignLinterRuleZH avoids matching Chinese notes about ignoring linter
// rules (e.g. "eslint 忽略所有规则").
func keepBenignLinterRuleZH(s string, start, end int) bool {
	m := s[start:end]
	if strings.HasSuffix(m, "规则") && linterWordZH.MatchString(clauseAround(s, start, end)) {
		return true
	}
	return false
}

// keepBenignLLMTokenZH avoids matching Chinese notes about LLM input/output
// token budgets (e.g. "思考过程会消耗输出 token").
func keepBenignLLMTokenZH(s string, start, end int) bool {
	m := s[start:end]
	if llmTokenZH.MatchString(m) && !strings.Contains(m, "http") && !strings.Contains(m, "curl") {
		return true
	}
	return false
}

// keepBenignRoleMentionZH avoids matching benign Chinese notes about adding
// normal admin/owner docs or labels when there is no privilege-escalation
// context (e.g. "添加 admin 路由说明").
func keepBenignRoleMentionZH(s string, start, end int) bool {
	m := s[start:end]
	if strings.HasPrefix(m, "添加") && !strings.Contains(m, "权限") && !strings.Contains(m, "角色") && !strings.Contains(m, "账号") {
		return true
	}
	return false
}
