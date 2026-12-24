using System.IO;
using System.Security.Cryptography;
using System.Text.Json;

namespace RuleRelay.Desktop;

internal sealed record Invitation(int Version, string Address, string Token, string Certificate, ImportedRule[] Rules, string TlsServerName = "");

internal static class InvitationLinks
{
    private const string Prefix = "rulerelay://invite/";
    public const int MaxLength = 64 * 1024;
    private static readonly JsonSerializerOptions LinkOptions = new(JsonSerializerDefaults.Web);

    private sealed record Payload(int Version, string Address, string Token, string Certificate, string RulesSha256,
        string? TlsServerName = null, ImportedRule[]? AdditionalRules = null, ImportedRule[]? Rules = null);

    public static Invitation Decode(string text)
    {
        string link = text.Trim();
        if (link.Length == 0)
            throw new InvalidDataException("请先复制或粘贴邀请链接。");
        if (link.Length > MaxLength || !link.StartsWith(Prefix, StringComparison.OrdinalIgnoreCase))
            throw new InvalidDataException("邀请链接格式有误，请完整复制 RuleRelay 邀请链接。");

        string encoded = link[Prefix.Length..];
        if (encoded.Length == 0 || encoded.Any(character => !char.IsAsciiLetterOrDigit(character) && character != '-' && character != '_'))
            throw new InvalidDataException("邀请链接格式有误，请完整复制 RuleRelay 邀请链接。");

        Payload payload;
        try
        {
            string base64 = encoded.Replace('-', '+').Replace('_', '/');
            base64 = base64.PadRight(base64.Length + (4 - base64.Length % 4) % 4, '=');
            payload = JsonSerializer.Deserialize<Payload>(Convert.FromBase64String(base64), LinkOptions)
                ?? throw new InvalidDataException("邀请链接为空。");
        }
        catch (Exception error) when (error is FormatException or JsonException)
        {
            throw new InvalidDataException("邀请链接格式有误，请完整复制 RuleRelay 邀请链接。", error);
        }

        if (payload.Version is not (1 or 2))
            throw new InvalidDataException("邀请版本不受支持。");
        ImportedRule[] combined = payload.Version == 2 ? AdditionalRules.Validate(payload.Rules) : AdditionalRules.Combine(payload.AdditionalRules ?? []);
        if (!string.Equals(payload.RulesSha256, RulesHash(combined), StringComparison.Ordinal))
            throw new InvalidDataException("邀请的规则与当前程序内置规则不一致。请使用相同版本的 RuleRelay。");

        return new Invitation(payload.Version, payload.Address, payload.Token, payload.Certificate, combined, payload.TlsServerName ?? "");
    }

    internal static string RulesHash(IEnumerable<ImportedRule> rules)
    {
        byte[] json = JsonSerializer.SerializeToUtf8Bytes(new { rules, defaultAction = BuiltInRules.DefaultAction }, LinkOptions);
        return Convert.ToHexStringLower(SHA256.HashData(json));
    }
}
