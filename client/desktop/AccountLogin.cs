using System.IO;
using System.Net;
using System.Net.Http;
using System.Net.Http.Json;
using System.Security.Authentication;
using System.Security.Cryptography;
using System.Security.Cryptography.X509Certificates;
using System.Text.Json;

namespace RuleRelay.Desktop;

internal sealed record RuleSnapshot(string Version, ImportedRule[] Rules);
internal sealed record LoginReply(string Token, string Version, ImportedRule[] Rules);
internal sealed record ReceiverIdentity(string Host, X509Certificate2 Certificate) : IDisposable
{
    public string Fingerprint => Certificate.GetCertHashString(HashAlgorithmName.SHA256);
    public void Dispose() => Certificate.Dispose();
}

internal static class AccountLogin
{
    private sealed record Discovery(string ServerName);

    private static HttpClient Client(string address, Func<X509Certificate2, bool> accept) =>
        new(new HttpClientHandler
        {
            AllowAutoRedirect = false,
            UseProxy = false,
            UseCookies = false,
            SslProtocols = SslProtocols.Tls13,
            ServerCertificateCustomValidationCallback = (_, cert, _, _) => cert is not null && accept(cert)
        })
        {
            BaseAddress = new Uri($"https://{address}/"),
            Timeout = TimeSpan.FromSeconds(10),
            MaxResponseContentBufferSize = 4 * 1024 * 1024
        };

    public static async Task<ReceiverIdentity> Discover(string address)
    {
        // Anonymous probe only. Login uses a separate, pinned TLS connection.
        byte[]? observed = null;
        using var client = Client(address, cert =>
        {
            observed = cert.RawData;
            return cert.NotBefore <= DateTime.Now && DateTime.Now < cert.NotAfter;
        });
        using var result = await client.GetAsync("v1/identity");
        if (!result.IsSuccessStatusCode || observed is null)
            throw new InvalidDataException("入口不支持账号登录，请检查地址或使用旧版邀请。");
        var info = await result.Content.ReadFromJsonAsync<Discovery>();
        var cert = X509CertificateLoader.LoadCertificate(observed);
        if (info is null || string.IsNullOrWhiteSpace(info.ServerName) ||
            !cert.MatchesHostname(info.ServerName, allowCommonName: false))
        {
            cert.Dispose();
            throw new InvalidDataException("接收端身份与证书不匹配。");
        }
        return new ReceiverIdentity(info.ServerName, cert);
    }

    public static async Task<LoginReply> Authenticate(string address, ReceiverIdentity identity, string username, string password)
    {
        using var client = Client(address, cert => cert.GetCertHashString(HashAlgorithmName.SHA256) == identity.Fingerprint &&
            cert.MatchesHostname(identity.Host, allowCommonName: false) &&
            cert.NotBefore <= DateTime.Now && DateTime.Now < cert.NotAfter);
        using var result = await client.PostAsJsonAsync("v1/login", new { username, password });
        if (result.StatusCode == HttpStatusCode.Unauthorized)
            throw new InvalidDataException("账号或密码不正确，或参与者已被停用。");
        if (result.StatusCode == HttpStatusCode.TooManyRequests)
            throw new InvalidDataException("登录尝试过多，请稍后再试。");
        result.EnsureSuccessStatusCode();
        var reply = await result.Content.ReadFromJsonAsync<LoginReply>() ?? throw new InvalidDataException("登录响应为空。");
        var rules = AdditionalRules.Validate(reply.Rules);
        if (InvitationLinks.RulesHash(rules) != reply.Version)
            throw new InvalidDataException("规则校验失败。");
        return reply with { Rules = rules };
    }
}
