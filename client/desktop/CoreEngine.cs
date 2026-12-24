using System.Diagnostics;
using System.IO;
using System.Text;
using System.Text.Json;

namespace RuleRelay.Desktop;

internal sealed record EnginePlan(object Configuration, Dictionary<string, string> Environment, bool UseTun = false);

internal sealed class CoreEngine(string directory)
{
    public ProcessStartInfo Command(params string[] arguments)
    {
        string executable = Path.Combine(AppContext.BaseDirectory, "rule-relay.exe");
        if (!File.Exists(executable))
            throw new FileNotFoundException("找不到转发内核 rule-relay.exe。请使用完整的 RuleRelay 应用目录。", executable);

        Directory.CreateDirectory(directory);
        var info = new ProcessStartInfo(executable)
        {
            WorkingDirectory = directory,
            CreateNoWindow = true,
            UseShellExecute = false,
            RedirectStandardOutput = true,
            RedirectStandardError = true,
            StandardOutputEncoding = Encoding.UTF8,
            StandardErrorEncoding = Encoding.UTF8
        };
        foreach (string argument in arguments)
            info.ArgumentList.Add(argument);
        return info;
    }

    public (Process Process, string ConfigurationPath) Prepare(EnginePlan plan)
    {
        string path = Path.Combine(directory, $"session-{Guid.NewGuid():N}.json");
        var info = Command("client", "-watch-parent", "-config", path);
        if (plan.UseTun)
            info.ArgumentList.Add("-tun");
        info.RedirectStandardInput = true;
        foreach ((string name, string value) in plan.Environment)
            info.Environment[name] = value;
        File.WriteAllText(path, JsonSerializer.Serialize(plan.Configuration, SettingsStore.JsonOptions));
        return (new Process { StartInfo = info }, path);
    }
}
