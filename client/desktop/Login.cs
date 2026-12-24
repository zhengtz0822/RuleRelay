using System.IO;
using System.Security.Cryptography;
using System.Security.Cryptography.X509Certificates;
using System.Text.Json;
using System.Windows;

namespace RuleRelay.Desktop;

public partial class MainWindow
{
    private const string RulesPrefix = "rule-relay:rules ";
    private string _preset = "";
    private string _fingerprint = "";

    private void LoadEndpoint()
    {
        string file = Path.Combine(AppContext.BaseDirectory, "receiver.txt");
        if (!File.Exists(file)) return;
        string[] lines = File.ReadAllLines(file);
        _preset = Address(lines.FirstOrDefault() ?? "", "预设入口");
        _fingerprint = lines.ElementAtOrDefault(1)?.Trim().Replace(":", "").ToUpperInvariant() ?? "";
        if (_settings.Client.Address.Length == 0)
            _settings.Client.Address = _preset;
    }

    private static bool IsUsable(X509Certificate2 cert, string host) =>
        cert.NotBefore.ToUniversalTime() <= DateTime.UtcNow && cert.NotAfter.ToUniversalTime() > DateTime.UtcNow &&
        cert.MatchesHostname(host.TrimEnd('.'), allowCommonName: false);

    private async void SignIn(object sender, RoutedEventArgs e)
    {
        if (!CanImportInvitation) return;
        _importingInvitation = true;
        RefreshMode();
        try
        {
            string address = Address(Endpoint.Text, "接收端入口");
            string username = Required(Account.Text, "账号");
            string password = LoginPassword.Password;
            LoginPassword.Clear();
            if (password.Length == 0) throw new InvalidDataException("请输入密码。");
            string expected = string.Equals(_preset, address, StringComparison.OrdinalIgnoreCase) ? _fingerprint : "";
            if (expected.Length == 0 && File.Exists(_settings.Client.Certificate))
            {
                using var previous = X509Certificate2.CreateFromPem(File.ReadAllText(_settings.Client.Certificate));
                if (previous.GetCertHashString(HashAlgorithmName.SHA256) is string hash &&
                    Path.GetFileName(_settings.Client.Certificate) == $"relay-public-{hash}.pem")
                    expected = hash;
            }
            WriteLog("正在验证接收端身份…");
            using var identity = await AccountLogin.Discover(address);
            if (_closing) return;
            if (expected.Length > 0 && identity.Fingerprint != expected && _preset == address && _fingerprint.Length > 0)
                throw new InvalidDataException("证书与预设指纹不一致，请联系管理员核对 receiver.txt。");
            if (identity.Fingerprint != expected && MessageBox.Show(this,
                $"请先与管理员核对证书 SHA-256 指纹。\n\n入口  {address}\n证书主机  {identity.Host}\n\n{identity.Fingerprint[..32]}\n{identity.Fingerprint[32..]}\n\n确认一致后才会发送登录信息。是否继续？",
                "核对接收端身份", MessageBoxButton.YesNo, MessageBoxImage.Warning, MessageBoxResult.No) != MessageBoxResult.Yes) return;
            var login = await AccountLogin.Authenticate(address, identity, username, password);
            if (_closing) return;
            ApplyInvitation(address, Token(login.Token, "设备令牌"), identity.Certificate, identity.Host, login.Rules);
            WriteLog($"登录成功，已载入 {login.Rules.Length} 条规则。点击启动客户端即可连接。");
        }
        catch (Exception error) { WriteLog($"登录失败。{error.Message}"); }
        finally
        {
            _importingInvitation = false;
            if (!_closing) RefreshMode();
        }
    }

    private void ReceiveRules(string json)
    {
        try
        {
            RuleSnapshot snapshot = JsonSerializer.Deserialize<RuleSnapshot>(json, SettingsStore.JsonOptions)
                ?? throw new InvalidDataException("规则为空。");
            ImportedRule[] rules = AdditionalRules.Validate(snapshot.Rules);
            if (InvitationLinks.RulesHash(rules) != snapshot.Version)
                throw new InvalidDataException("规则摘要不匹配。");
            _settings.Client.Snapshot = rules;
            RuleGrid.ItemsSource = rules;
            BuiltInRulesExpander.Header = $"分流规则（{rules.Length} 条） · {snapshot.Version[..10]}";
            _store.Save(_settings);
        }
        catch (Exception error) { WriteLog($"保存同步规则失败。{error.Message}"); }
    }
}
