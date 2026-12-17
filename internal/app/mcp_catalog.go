package app

// MCPCatalogEntry is a vendor's own remote server, offered for adding.
type MCPCatalogEntry struct {
	Name, Title, Line, Category string
	URL                         string
	Login                       bool             // signs in with the browser
	Header                      string           // takes a token in this header instead
	Sites                       []MCPCatalogSite // the same service in other regions
	Hosted                      bool             // also runs at the user's own address
}

type MCPCatalogSite struct{ Name, URL string }

// MCPCatalog lists the servers by category, in display order.
var MCPCatalog = []MCPCatalogEntry{
	{Name: "github", Title: "GitHub", Line: "议题、拉取请求和代码搜索，需要访问令牌", Category: "开发", URL: "https://api.githubcopilot.com/mcp/", Header: "Authorization"},
	{Name: "gitlab", Title: "GitLab", Line: "查看和更新议题、合并请求", Category: "开发", URL: "https://gitlab.com/api/v4/mcp", Login: true, Hosted: true},
	{Name: "context7", Title: "Context7", Line: "各种代码库的最新文档和示例，无需登录", Category: "开发", URL: "https://mcp.context7.com/mcp"},
	{Name: "vercel", Title: "Vercel", Line: "查看部署和日志", Category: "开发", URL: "https://mcp.vercel.com", Login: true},
	{Name: "cloudflare", Title: "Cloudflare", Line: "管理 Workers、DNS 等账号资源", Category: "开发", URL: "https://mcp.cloudflare.com/mcp", Login: true},
	{Name: "supabase", Title: "Supabase", Line: "查询数据库和管理项目", Category: "开发", URL: "https://mcp.supabase.com/mcp", Login: true},
	{Name: "neon", Title: "Neon", Line: "执行 SQL，管理 Postgres 分支", Category: "开发", URL: "https://mcp.neon.tech/mcp", Login: true},
	{Name: "netlify", Title: "Netlify", Line: "部署站点，查看构建", Category: "开发", URL: "https://mcp.netlify.com/mcp", Login: true},
	{Name: "sentry", Title: "Sentry", Line: "排查错误和相关事件", Category: "监控", URL: "https://mcp.sentry.dev/mcp", Login: true},
	{Name: "datadog", Title: "Datadog", Line: "搜索日志、指标和监控项", Category: "监控", URL: "https://mcp.datadoghq.com/v1/mcp", Login: true, Sites: []MCPCatalogSite{
		{"US1（美国东部）", "https://mcp.datadoghq.com/v1/mcp"},
		{"US3（美国西部）", "https://mcp.us3.datadoghq.com/v1/mcp"},
		{"US5（美国中部）", "https://mcp.us5.datadoghq.com/v1/mcp"},
		{"EU（欧洲）", "https://mcp.datadoghq.eu/v1/mcp"},
		{"AP1（日本）", "https://mcp.ap1.datadoghq.com/v1/mcp"},
		{"AP2（澳大利亚）", "https://mcp.ap2.datadoghq.com/v1/mcp"},
		{"UK1（英国）", "https://mcp.uk1.datadoghq.com/v1/mcp"},
	}},
	{Name: "posthog", Title: "PostHog", Line: "查询产品分析和功能开关", Category: "监控", URL: "https://mcp.posthog.com/mcp", Login: true},
	{Name: "linear", Title: "Linear", Line: "查看和更新任务、项目", Category: "文档与任务", URL: "https://mcp.linear.app/mcp", Login: true},
	{Name: "atlassian", Title: "Atlassian", Line: "Jira 任务和 Confluence 页面", Category: "文档与任务", URL: "https://mcp.atlassian.com/v2/mcp", Login: true},
	{Name: "notion", Title: "Notion", Line: "搜索、阅读和编辑页面", Category: "文档与任务", URL: "https://mcp.notion.com/mcp", Login: true},
	{Name: "clickup", Title: "ClickUp", Line: "管理任务、列表和文档", Category: "文档与任务", URL: "https://mcp.clickup.com/mcp", Login: true},
	{Name: "airtable", Title: "Airtable", Line: "查询和编辑多维表格", Category: "文档与任务", URL: "https://mcp.airtable.com/mcp", Login: true},
	{Name: "todoist", Title: "Todoist", Line: "添加、整理和完成待办", Category: "文档与任务", URL: "https://ai.todoist.net/mcp", Login: true},
	{Name: "zapier", Title: "Zapier", Line: "执行你在 Zapier 里配好的操作", Category: "文档与任务", URL: "https://mcp.zapier.com/api/v1/connect", Login: true},
	{Name: "granola", Title: "Granola", Line: "搜索会议笔记和转写", Category: "更多", URL: "https://mcp.granola.ai/mcp", Login: true},
	{Name: "stripe", Title: "Stripe", Line: "查询付款、客户和订阅", Category: "更多", URL: "https://mcp.stripe.com", Login: true},
	{Name: "intercom", Title: "Intercom", Line: "搜索对话、联系人和文章", Category: "更多", URL: "https://mcp.intercom.com/mcp", Login: true, Sites: []MCPCatalogSite{
		{"US（美国）", "https://mcp.intercom.com/mcp"},
		{"EU（欧洲）", "https://mcp.eu.intercom.com/mcp"},
	}},
}
