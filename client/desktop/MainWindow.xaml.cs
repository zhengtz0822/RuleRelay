using System.ComponentModel;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Security.Cryptography.X509Certificates;
using System.Security.Principal;
using System.Text;
using System.Text.Json;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using Microsoft.Win32;

namespace RuleRelay.Desktop;

public partial class MainWindow : Window
{
    private readonly SettingsStore _store;
    private readonly CoreEngine _engine;
    private readonly DesktopSettings _settings = new();
    private readonly ModeState _state = new();
    private bool _closing;
    private bool _importingInvitation;

    public MainWindow()
    {
        _store = new SettingsStore(DesktopPaths.DataDirectory);
        _engine = new CoreEngine(_store.DirectoryPath);
        InitializeComponent();
        bool settingsLoaded = true;
        try
        {
            _settings = _store.Load();
        }
        catch (Exception error)
        {
            settingsLoaded = false;
            WriteLog($"读取设置失败。{error.Message}");
            if (error is CryptographicException)
                WriteLog("当前 Windows 账户无法解密已保存的令牌，请重新登录或导入邀请。");
        }

        try { LoadEndpoint(); }
        catch (Exception error) { WriteLog(error.Message); }
        ShowClientProfile();
        if (_state.Logs.Count == 0)
            WriteLog("可使用账号密码登录，也可以导入邀请。");
        WriteLog($"数据文件夹：{_store.DirectoryPath}");
        RefreshMode();
        if (settingsLoaded && Environment.GetCommandLineArgs().Contains("--start-client", StringComparer.Ordinal))
            Loaded += (_, _) => StartMode(this, new RoutedEventArgs());
    }

    private void ShowClientProfile()
    {
        ClientPanel.DataContext = _settings.Client;
        ImportedRule[] rules = _settings.Client.Rules;
        RuleGrid.ItemsSource = rules;
        BuiltInRulesExpander.Header = $"分流规则（{rules.Length} 条）";
        ClientToken.Password = _settings.Client.Credential.Token;
        RefreshClientCredentialStatus();
    }

    private void RefreshClientCredentialStatus()
    {
        string token = _settings.Client.Credential.Token.Trim();
        bool ready = IsValidToken(token);
        ClientCredentialStatus.Text = ready ? "已保存连接凭据" : "请登录或导入邀请";
        if (ready && !string.IsNullOrWhiteSpace(_settings.Client.TlsServerName))
            ClientCredentialStatus.Text += $" · TLS 校验 {_settings.Client.TlsServerName}";
        ClientCredentialStatus.Foreground = (Brush)FindResource(ready ? "Accent" : "SecondaryText");
    }

    private void RefreshMode()
    {
        ModeState state = _state;
        ModeStatus.Text = state.Status;
        ModeDot.Fill = StatusBrush(state);
        StopButton.IsEnabled = state.Process is not null && !state.StopRequested;
        ImportInviteButton.IsEnabled = CanImportInvitation;
        ImportInviteLinkButton.IsEnabled = CanImportInvitation;
        PasteInviteLinkButton.IsEnabled = CanImportInvitation;
        InviteLinkInput.IsEnabled = CanImportInvitation;
        RefreshClientCredentialStatus();
        LoginButton.IsEnabled = Endpoint.IsEnabled = AutoSync.IsEnabled = CanImportInvitation;
        StartButton.IsEnabled = CanImportInvitation;
    }

    private Brush StatusBrush(ModeState state)
    {
        return state.Status switch
        {
            "运行中" => (Brush)FindResource("Accent"),
            "启动中" or "停止中" => Brushes.Goldenrod,
            "启动失败" or "异常退出" => (Brush)FindResource("Danger"),
            _ => Brushes.SlateGray
        };
    }

    private async void StartMode(object sender, RoutedEventArgs e)
    {
        ModeState state = _state;
        if (!CanImportInvitation)
            return;

        Process? process = null;
        string? configuration = null;
        state.StopRequested = false;
        bool ready = false;
        bool automatic = false;
        try
        {
            EnginePlan plan = BuildClientPlan();
            automatic = plan.UseTun;
            _store.Save(_settings);
            if (plan.UseTun && !IsAdministrator())
            {
                StartElevatedClient();
                return;
            }
            (process, configuration) = _engine.Prepare(plan);
            if (!process.Start())
                throw new InvalidOperationException("无法启动转发内核。");

            state.Process = process;
            state.Status = "启动中";
            RefreshMode();
            WriteLog("正在启动转发内核…");
            Task stdout = ReadLines(process.StandardOutput, isCoreOutput: true);
            Task stderr = ReadLines(process.StandardError, isCoreOutput: false);
            await process.WaitForExitAsync();
            await Task.WhenAll(stdout, stderr);
            state.Status = state.StopRequested ? "已停止" : ready ? "异常退出" : "启动失败";
            WriteLog(state.StopRequested ? "已停止。" : $"内核退出，退出码 {process.ExitCode}。");
        }
        catch (Exception error)
        {
            state.Status = ready ? "异常退出" : "启动失败";
            WriteLog(error.Message);
            if (state.Process is not null)
                CloseInput(state.Process);
        }
        finally
        {
            state.Process = null;
            process?.Dispose();
            DeleteConfiguration(configuration);
            if (!_closing)
                RefreshMode();
        }

        async Task ReadLines(StreamReader stream, bool isCoreOutput)
        {
            while (await stream.ReadLineAsync() is { } line)
            {
                if (isCoreOutput && line.StartsWith(RulesPrefix, StringComparison.Ordinal))
                {
                    ReceiveRules(line[RulesPrefix.Length..]);
                    continue;
                }
                string readyMarker = automatic ? "TUN listening on " : "explicit proxy listening on ";
                if (line.Contains(readyMarker, StringComparison.Ordinal))
                {
                    ready = true;
                    DeleteConfiguration(configuration);
                    if (!state.StopRequested && !_closing)
                    {
                        state.Status = "运行中";
                        RefreshMode();
                    }
                }
                WriteLog(line, addTimestamp: false);
            }
        }
    }

    private void StopMode(object sender, RoutedEventArgs e)
    {
        ModeState state = _state;
        if (state.Process is null)
            return;

        state.StopRequested = true;
        state.Status = "停止中";
        CloseInput(state.Process);
        RefreshMode();
    }

    private void WindowClosing(object? sender, CancelEventArgs e)
    {
        _closing = true;

        ModeState state = _state;
        if (state.Process is not null)
        {
            state.StopRequested = true;
            CloseInput(state.Process);
            // Give the child time to exit before the WPF dispatcher shuts down.
            if (!state.Process.WaitForExit(4000))
                state.Process.Kill();
        }
    }

    private static void CloseInput(Process process)
    {
        try { process.StandardInput.Close(); }
        catch (IOException) { }
        catch (InvalidOperationException) { }
    }

    private static void DeleteConfiguration(string? path)
    {
        if (path is null)
            return;
        try { File.Delete(path); }
        catch (IOException) { }
        catch (UnauthorizedAccessException) { }
    }

    private EnginePlan BuildClientPlan()
    {
        ClientProfile client = _settings.Client;
        string listen = client.UseTun ? "127.0.0.1:8780" : Address(client.Listen, "本机代理地址");
        string address = client.Address.Trim();
        IReadOnlyList<ImportedRule> rules = client.Rules;
        var environment = new Dictionary<string, string>();
        string certificate = "";
        string serverName = "";
        const string tokenEnv = "RULE_RELAY_TOKEN";
        if (address.Length > 0)
        {
            address = Address(address, "接收端地址");
            if (client.Certificate.Trim().Length > 0)
                certificate = ExistingFile(client.Certificate, "接收端公开证书");
            serverName = ResolveClientTlsServerName(client, address, certificate);
            environment[tokenEnv] = ResolveClientToken(client);
        }
        else if (client.UseTun || rules.Any(rule => rule.Action == "relay"))
        {
            throw new InvalidDataException("转发规则需要填写接收端地址。");
        }

        var config = new
        {
            listen,
            relay = new { address, tokenEnv, caFile = certificate, serverName },
            rules,
            syncRules = client.SyncRules,
            defaultAction = BuiltInRules.DefaultAction,
            presence = new
            {
                nickname = client.Nickname.Trim(),
                system = client.ShareSystem ? RuntimeInformation.OSDescription : ""
            }
        };
        return new EnginePlan(config, environment, client.UseTun);
    }

    private string ResolveClientTlsServerName(ClientProfile client, string address, string certificatePath)
    {
        string name = CertificateHost(client.TlsServerName, address);
        if (certificatePath.Length == 0)
        {
            if (!string.IsNullOrWhiteSpace(client.TlsServerName))
                throw new InvalidDataException("邀请中的公开证书缺失，请重新登录或导入邀请。");
            return name;
        }

        using var certificate = X509Certificate2.CreateFromPem(File.ReadAllText(certificatePath));
        string managedPath = Path.Combine(_store.DirectoryPath, $"relay-public-{certificate.GetCertHashString(HashAlgorithmName.SHA256)}.pem");
        bool managed = string.Equals(certificatePath, managedPath, StringComparison.OrdinalIgnoreCase);

        // An older imported identity may have been saved before the TLS host was stored separately.
        if (managed && string.IsNullOrWhiteSpace(client.TlsServerName))
        {
            if (!certificate.MatchesHostname(name, allowCommonName: false) && certificate.Extensions["2.5.29.17"] is { } extension)
            {
                var names = new X509SubjectAlternativeNameExtension(extension.RawData, extension.Critical);
                string[] hosts = names.EnumerateDnsNames().Concat(names.EnumerateIPAddresses().Select(ip => ip.ToString()))
                    .Distinct(StringComparer.OrdinalIgnoreCase).ToArray();
                if (hosts.Length == 1 && certificate.MatchesHostname(hosts[0], allowCommonName: false))
                    name = hosts[0];
            }
            if (certificate.MatchesHostname(name, allowCommonName: false))
            {
                client.TlsServerName = name;
                RefreshClientCredentialStatus();
            }
        }

        if (!IsUsable(certificate, name))
            throw new InvalidDataException($"公开证书与 TLS 校验地址 {name} 不匹配，或证书已失效。请重新导入接收端邀请链接。");
        return name;
    }

    private string ResolveClientToken(ClientProfile client)
    {
        string token = client.Credential.Token.Trim();
        if (IsValidToken(token))
            return token;

        try
        {
            ClientProfile saved = _store.Load().Client;
            string savedToken = saved.Credential.Token.Trim();
            if (IsValidToken(savedToken) &&
                string.Equals(saved.Address.Trim(), client.Address.Trim(), StringComparison.OrdinalIgnoreCase) &&
                string.Equals(saved.Certificate.Trim(), client.Certificate.Trim(), StringComparison.OrdinalIgnoreCase))
            {
                client.Credential = saved.Credential;
                ClientToken.Password = savedToken;
                RefreshClientCredentialStatus();
                WriteLog("已从保存的邀请配置恢复连接令牌。");
                return savedToken;
            }
        }
        catch (Exception error)
        {
            WriteLog($"读取已保存令牌失败。{error.Message}");
        }

        throw new InvalidDataException("当前连接没有有效令牌。请登录或导入邀请，再启动客户端。");
    }

    private static bool IsAdministrator()
    {
        using WindowsIdentity identity = WindowsIdentity.GetCurrent();
        return new WindowsPrincipal(identity).IsInRole(WindowsBuiltInRole.Administrator);
    }

    private void StartElevatedClient()
    {
        if (MessageBox.Show(this, "自动分流需要创建 Windows 虚拟网卡。要以管理员身份重新打开 RuleRelay 并启动连接吗？",
                "启动自动分流", MessageBoxButton.YesNo, MessageBoxImage.Question, MessageBoxResult.No) != MessageBoxResult.Yes)
            return;

        var start = new ProcessStartInfo(Environment.ProcessPath ?? throw new InvalidOperationException("找不到 RuleRelay 程序路径。"))
        {
            Verb = "runas", UseShellExecute = true, WorkingDirectory = AppContext.BaseDirectory
        };
        start.ArgumentList.Add("--start-client");
        using Process? elevated = Process.Start(start);
        if (elevated is not null)
            Close();
    }

    private static string EndpointHost(string endpoint)
    {
        int separator = endpoint.LastIndexOf(':');
        return separator > 0 ? endpoint[..separator].Trim('[', ']') : "";
    }

    private static string CertificateHost(string value, string endpoint)
    {
        string host = string.IsNullOrWhiteSpace(value) ? EndpointHost(endpoint) : value.Trim();
        if (Uri.CheckHostName(host) == UriHostNameType.Unknown)
            throw new InvalidDataException("邀请中的 TLS 校验地址无效。");
        return host;
    }

    private bool CanImportInvitation => !_closing && !_importingInvitation && _state.Process is null;

    private async void ImportInvitation(object sender, RoutedEventArgs e)
    {
        if (!CanImportInvitation)
            return;
        _importingInvitation = true;
        RefreshMode();
        try
        {
            var picker = new OpenFileDialog { Title = "选择 RuleRelay 邀请", Filter = "RuleRelay 邀请|*.rrinvite", CheckFileExists = true };
            if (picker.ShowDialog(this) != true)
                return;
            if (new FileInfo(picker.FileName).Length > 4 * 1024 * 1024)
                throw new InvalidDataException("邀请文件过大。");
            string contents = await File.ReadAllTextAsync(picker.FileName);
            Invitation invite = JsonSerializer.Deserialize<Invitation>(contents, SettingsStore.JsonOptions)
                ?? throw new InvalidDataException("邀请文件为空。");
            ConfirmAndApplyInvitation(invite);
        }
        catch (Exception error)
        {
            ReportInvitationImportFailure(error);
        }
        finally
        {
            _importingInvitation = false;
            if (!_closing)
                RefreshMode();
        }
    }

    private void ImportInvitationLink(object sender, RoutedEventArgs e) => ImportInvitationLinkText(fromClipboard: false);

    private void PasteInvitationLink(object sender, RoutedEventArgs e) => ImportInvitationLinkText(fromClipboard: true);

    private void ImportInvitationLinkText(bool fromClipboard)
    {
        if (!CanImportInvitation)
            return;
        _importingInvitation = true;
        RefreshMode();
        try
        {
            string text = fromClipboard ? Clipboard.GetText() : InviteLinkInput.Text;
            ConfirmAndApplyInvitation(InvitationLinks.Decode(text));
        }
        catch (Exception error)
        {
            ReportInvitationImportFailure(error);
        }
        finally
        {
            _importingInvitation = false;
            if (!_closing)
                RefreshMode();
        }
    }

    private void ConfirmAndApplyInvitation(Invitation invite)
    {
        if (_closing || _state.Process is not null)
            return;
        if (invite.Version is not (1 or 2))
            throw new InvalidDataException("邀请版本不受支持。");
        string recipient = Address(invite.Address ?? "", "接收端地址");
        string token = Token(invite.Token ?? "", "连接令牌");
        string tlsServerName = CertificateHost(invite.TlsServerName, recipient);
        using var certificate = X509Certificate2.CreateFromPem(invite.Certificate ?? "");
        if (!IsUsable(certificate, tlsServerName))
            throw new InvalidDataException("邀请中的证书与 TLS 校验地址不匹配，或证书已失效。");
        if (invite.Version == 1)
            AdditionalRules.Extract(invite.Rules);
        ImportedRule[] imported = AdditionalRules.Validate(invite.Rules);
        int ruleCount = imported.Length;

        string identity = string.Equals(EndpointHost(recipient), tlsServerName, StringComparison.OrdinalIgnoreCase)
            ? "" : $"（TLS 校验 {tlsServerName}）";
        if (MessageBox.Show(this, $"连接 {recipient}{identity} 后使用 {ruleCount} 条分流规则？", "导入 RuleRelay 邀请",
                MessageBoxButton.YesNo, MessageBoxImage.Question, MessageBoxResult.Yes) != MessageBoxResult.Yes)
            return;

        ApplyInvitation(recipient, token, certificate, tlsServerName, imported);
        InviteLinkInput.Clear();
        WriteLog($"邀请已保存。连接 {recipient} 时将使用 {ruleCount} 条分流规则。");
    }

    private void ReportInvitationImportFailure(Exception error)
    {
        if (_closing)
            return;
        WriteLog($"导入邀请失败。{error.Message}");
        MessageBox.Show(this, error.Message, "导入邀请失败", MessageBoxButton.OK, MessageBoxImage.Warning);
    }

    private void ApplyInvitation(string address, string token, X509Certificate2 certificate, string tlsServerName, ImportedRule[] imported)
    {
        Directory.CreateDirectory(_store.DirectoryPath);
        string certificatePath = Path.Combine(_store.DirectoryPath, $"relay-public-{certificate.GetCertHashString(HashAlgorithmName.SHA256)}.pem");
        File.WriteAllText(certificatePath, certificate.ExportCertificatePem(), Encoding.ASCII);
        ClientProfile previous = _settings.Client;
        _settings.Client = new ClientProfile
        {
            Listen = previous.Listen, Address = address, TlsServerName = tlsServerName, Certificate = certificatePath, UseTun = previous.UseTun,
            Nickname = previous.Nickname, ShareSystem = previous.ShareSystem, Credential = new Credential { Token = token },
            Snapshot = AdditionalRules.Validate(imported), SyncRules = previous.SyncRules
        };
        try { _store.Save(_settings); }
        catch { _settings.Client = previous; throw; }
        ShowClientProfile();
        ClientDetails.IsExpanded = false;
    }

    private static string Required(string value, string label)
    {
        value = value.Trim();
        if (value.Length == 0)
            throw new InvalidDataException($"请填写{label}。");
        return value;
    }

    private static ushort Port(string value, string label, bool allowZero = false)
    {
        if (!ushort.TryParse(value.Trim(), NumberStyles.None, CultureInfo.InvariantCulture, out ushort port) || (!allowZero && port == 0))
            throw new InvalidDataException($"{label}应为 {(allowZero ? 0 : 1)} 到 65535 的数字。");
        return port;
    }

    private static string Address(string value, string label)
    {
        value = Required(value, label);
        int colon = value.LastIndexOf(':');
        if (colon <= 0 || Uri.CheckHostName(value[..colon]) == UriHostNameType.Unknown ||
            (value[..colon].Contains(':') && !value.StartsWith('[')))
            throw new InvalidDataException($"{label}应为 主机:端口。IPv6 地址需要方括号。");
        Port(value[(colon + 1)..], $"{label}的端口");
        return value;
    }

    private static string Token(string value, string label)
    {
        value = value.Trim();
        if (!IsValidToken(value))
            throw new InvalidDataException($"{label}应为 64 位十六进制字符。");
        return value;
    }

    private static bool IsValidToken(string value) => value.Length == 64 && value.All(Uri.IsHexDigit);

    private static string ExistingFile(string value, string label)
    {
        string path = Path.GetFullPath(Required(value, label));
        if (!File.Exists(path))
            throw new FileNotFoundException($"找不到{label}。", path);
        return path;
    }

    private void ApplyClientToken(object sender, RoutedEventArgs e)
    {
        try
        {
            string token = Token(ClientToken.Password, "客户端连接令牌");
            ClientProfile client = _settings.Client;
            Credential previous = client.Credential;
            client.Credential = new Credential { Token = token };
            try { _store.Save(_settings); }
            catch { client.Credential = previous; throw; }
            RefreshClientCredentialStatus();
            WriteLog("已应用并保存手动设置的连接令牌。");
        }
        catch (Exception error)
        {
            MessageBox.Show(this, error.Message, "应用令牌失败", MessageBoxButton.OK, MessageBoxImage.Warning);
        }
    }

    private void CopyProxyAddress(object sender, RoutedEventArgs e) =>
        CopyText($"http://{_settings.Client.Listen.Trim()}", "已复制本机代理地址。");

    private void CopyText(string value, string success)
    {
        if (value.Length == 0)
        {
            WriteLog("请先填写要复制的内容。");
            return;
        }
        try
        {
            Clipboard.SetText(value);
            WriteLog(success);
        }
        catch (Exception error)
        {
            WriteLog($"复制失败。{error.Message}");
        }
    }

    private void ChooseClientCertificate(object sender, RoutedEventArgs e) => ChooseFile(ClientCertificate);
    private void ChooseFile(TextBox field)
    {
        var dialog = new OpenFileDialog { Filter = "PEM 文件|*.pem;*.crt;*.cer;*.key|所有文件|*.*", CheckFileExists = true };
        if (dialog.ShowDialog(this) == true)
            field.SetCurrentValue(TextBox.TextProperty, dialog.FileName);
    }

    private void SaveSettings(object sender, RoutedEventArgs e)
    {
        try
        {
            _store.Save(_settings);
            WriteLog("已保存设置。正在运行的模式重启后应用新配置。");
        }
        catch (Exception error)
        {
            WriteLog($"保存失败。{error.Message}");
        }
    }

    private void OpenDataDirectory(object sender, RoutedEventArgs e)
    {
        try
        {
            Directory.CreateDirectory(_store.DirectoryPath);
            Process.Start(new ProcessStartInfo(_store.DirectoryPath) { UseShellExecute = true })?.Dispose();
        }
        catch (Exception error)
        {
            WriteLog(error.Message);
        }
    }

    private void WriteLog(string message, bool addTimestamp = true)
    {
        Queue<string> logs = _state.Logs;
        if (logs.Count >= 120)
            logs.Dequeue();
        logs.Enqueue(addTimestamp ? $"{DateTime.Now:HH:mm:ss}  {message}" : message);
        if (!_closing)
            UpdateLogBox();
    }

    private void UpdateLogBox()
    {
        LogBox.Text = string.Join(Environment.NewLine, _state.Logs);
        LogBox.ScrollToEnd();
    }

    private sealed class ModeState
    {
        public Process? Process { get; set; }
        public bool StopRequested { get; set; }
        public string Status { get; set; } = "未运行";
        public Queue<string> Logs { get; } = new();
    }
}
