using System.IO;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace RuleRelay.Desktop;

internal sealed class DesktopSettings
{
    public int Version { get; set; }
    public ClientProfile Client { get; set; } = new();
}

internal sealed class ClientProfile
{
    public string Listen { get; set; } = "127.0.0.1:8780";
    public string Address { get; set; } = "";
    public string TlsServerName { get; set; } = "";
    public bool UseTun { get; set; } = true;
    public string Certificate { get; set; } = "";
    public string Nickname { get; set; } = "";
    public bool ShareSystem { get; set; }
    public Credential Credential { get; set; } = new();
    public bool SyncRules { get; set; } = true;
    public ImportedRule[]? Snapshot { get; set; }
    [JsonIgnore] public ImportedRule[] Rules => Snapshot ?? RuleRelay.Desktop.AdditionalRules.Combine(AdditionalRules);
    public ImportedRule[] AdditionalRules { get; set; } = [];
}

internal sealed class Credential
{
    public string EncryptedToken { get; set; } = "";
    [JsonIgnore]
    public string Token { get; set; } = "";

    public void Unseal()
    {
        if (EncryptedToken.Length == 0)
            return;

        byte[] encrypted = Convert.FromBase64String(EncryptedToken);
        byte[] plain = ProtectedData.Unprotect(encrypted, null, DataProtectionScope.CurrentUser);
        try
        {
            Token = Encoding.UTF8.GetString(plain);
        }
        finally
        {
            CryptographicOperations.ZeroMemory(plain);
        }
    }

    public void Seal()
    {
        if (Token.Length == 0)
        {
            EncryptedToken = "";
            return;
        }

        byte[] plain = Encoding.UTF8.GetBytes(Token);
        try
        {
            EncryptedToken = Convert.ToBase64String(ProtectedData.Protect(plain, null, DataProtectionScope.CurrentUser));
        }
        finally
        {
            CryptographicOperations.ZeroMemory(plain);
        }
    }
}

internal sealed class SettingsStore(string directory)
{
    internal static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web)
    {
        WriteIndented = true,
        RespectNullableAnnotations = true
    };

    public string DirectoryPath { get; } = directory;
    private string FilePath => Path.Combine(DirectoryPath, "client-settings.json");

    public DesktopSettings Load()
    {
        string path = File.Exists(FilePath) ? FilePath : Path.Combine(DirectoryPath, "settings.json");
        if (!File.Exists(path))
            return new DesktopSettings();

        var settings = JsonSerializer.Deserialize<DesktopSettings>(File.ReadAllText(path), JsonOptions)
            ?? throw new InvalidDataException("设置文件为空。");
        settings.Client.AdditionalRules = AdditionalRules.Normalize(settings.Client.AdditionalRules);
        if (settings.Client.Snapshot is not null)
            settings.Client.Snapshot = AdditionalRules.Validate(settings.Client.Snapshot);
        settings.Client.Credential.Unseal();
        return settings;
    }

    public void Save(DesktopSettings settings)
    {
        settings.Version = Math.Max(settings.Version, 1);
        settings.Client.Credential.Seal();
        Directory.CreateDirectory(DirectoryPath);
        string temporary = Path.Combine(DirectoryPath, $"settings-{Guid.NewGuid():N}.tmp");
        try
        {
            File.WriteAllText(temporary, JsonSerializer.Serialize(settings, JsonOptions));
            File.Move(temporary, FilePath, overwrite: true);
        }
        finally
        {
            File.Delete(temporary);
        }
    }
}
