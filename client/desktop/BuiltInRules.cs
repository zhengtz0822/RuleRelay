using System.Globalization;
using System.IO;
using System.Net;
using System.Net.Sockets;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace RuleRelay.Desktop;

internal sealed record ImportedRule(string Host, ushort Port, string Action)
{
    [JsonIgnore]
    public string DisplayPort => Port == 0 ? "所有端口" : Port.ToString(CultureInfo.InvariantCulture);
    [JsonIgnore]
    public string DisplayAction => Action switch
    {
        "relay" => "经中继",
        "direct" => "直连",
        "block" => "阻断",
        _ => Action
    };
}

internal static class BuiltInRules
{
    public const string DefaultAction = "direct";
    public static IReadOnlyList<ImportedRule> Rules { get; } = Load();

    private static IReadOnlyList<ImportedRule> Load()
    {
        using Stream stream = typeof(BuiltInRules).Assembly.GetManifestResourceStream("RuleRelay.Desktop.BuiltInRules.json")
            ?? throw new InvalidDataException("找不到内置分流规则。");
        ImportedRule[] rules = JsonSerializer.Deserialize<ImportedRule[]>(stream, SettingsStore.JsonOptions)
            ?? throw new InvalidDataException("内置分流规则为空。");
        if (rules.Length == 0)
            throw new InvalidDataException("内置分流规则为空。");
        return Array.AsReadOnly(rules);
    }
}

internal static class AdditionalRules
{
    public static ImportedRule[] Normalize(IEnumerable<ImportedRule> rules) => Check(rules, true);

    public static ImportedRule[] Validate(ImportedRule[]? rules)
    {
        if (rules is null || rules.Length is 0 or > 10000)
            throw new InvalidDataException("规则数量无效。");
        return Check(rules, false);
    }

    private static ImportedRule[] Check(IEnumerable<ImportedRule> rules, bool onlyRelay)
    {
        var normalized = new List<ImportedRule>();
        foreach (ImportedRule entry in rules)
        {
            int index = normalized.Count + 1;
            if (entry is null || entry.Action is not ("relay" or "direct" or "block") || (onlyRelay && entry.Action != "relay"))
                throw new InvalidDataException($"第 {index} 条规则的动作无效。");

            string host = (entry.Host ?? "").Trim().TrimEnd('.').ToLowerInvariant();
            bool wildcard = host.StartsWith("*.", StringComparison.Ordinal);
            string name = wildcard ? host[2..] : host;
            if ((name.Contains(':') || name.Count(c => c == '.') == 3) && IPAddress.TryParse(name, out IPAddress? ip))
            {
                if (wildcard || (ip.AddressFamily == AddressFamily.InterNetworkV6 && ip.ScopeId != 0))
                    throw new InvalidDataException($"第 {index} 条规则的 IP 地址格式无效。");
                host = ip.ToString();
            }
            else if (name.Length > 253 || name.Split('.').Any(label => label.Length is 0 or > 63 ||
                label.StartsWith('-') || label.EndsWith('-') || label.Any(character => !char.IsAsciiLetterOrDigit(character) && character != '-')))
            {
                throw new InvalidDataException($"第 {index} 条规则的 host 应为域名、IP 或 *.域名。");
            }

            normalized.Add(new ImportedRule(host, entry.Port, entry.Action));
        }
        return normalized.ToArray();
    }

    public static ImportedRule[] Combine(IEnumerable<ImportedRule> additional) =>
        BuiltInRules.Rules.Concat(Normalize(additional)).ToArray();

    public static ImportedRule[] Extract(ImportedRule[]? combined)
    {
        if (combined is null || combined.Length < BuiltInRules.Rules.Count ||
            !combined.Take(BuiltInRules.Rules.Count).SequenceEqual(BuiltInRules.Rules))
            throw new InvalidDataException("邀请的内置规则与当前程序不一致，请使用相同版本的 RuleRelay。");
        return Normalize(combined.Skip(BuiltInRules.Rules.Count));
    }
}
