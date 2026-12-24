using System.IO;
using System.Runtime.InteropServices;
using System.Windows.Interop;
using System.Windows.Media;

namespace RuleRelay.Desktop;

internal static class Program
{
    [STAThread]
    public static int Main()
    {
        try
        {
            StartupLog.Write($"RuleRelay 启动。Windows {Environment.OSVersion.Version}，进程架构 {RuntimeInformation.ProcessArchitecture}，.NET {RuntimeInformation.FrameworkDescription}。");
            AppDomain.CurrentDomain.UnhandledException += (_, args) =>
                StartupLog.ReportFailure(args.ExceptionObject as Exception ?? new InvalidOperationException("发生未知运行错误。"));

            var app = new App();
            app.InitializeComponent();
            app.DispatcherUnhandledException += (_, args) =>
            {
                args.Handled = true;
                StartupLog.ReportFailure(args.Exception);
                app.Shutdown(1);
            };

            // The interface is lightweight; software rendering also avoids display driver startup failures.
            RenderOptions.ProcessRenderMode = RenderMode.SoftwareOnly;
            StartupLog.Write("正在初始化主窗口。");
            var window = new MainWindow();
            window.ContentRendered += (_, _) => StartupLog.Write("主窗口已显示。");
            int result = app.Run(window);
            StartupLog.Write($"程序退出，退出码 {result}。");
            return result;
        }
        catch (Exception error)
        {
            StartupLog.ReportFailure(error);
            return 1;
        }
    }
}

internal static class DesktopPaths
{
    public static string DataDirectory
    {
        get
        {
            string? configuredDirectory = Environment.GetEnvironmentVariable("RULE_RELAY_DESKTOP_DATA_DIR");
            return Path.GetFullPath(string.IsNullOrWhiteSpace(configuredDirectory)
                ? Path.Combine(AppContext.BaseDirectory, "data") : configuredDirectory);
        }
    }
}

internal static class StartupLog
{
    private static readonly object Gate = new();
    private static string? _path;
    private static int _reported;

    public static void Write(string message)
    {
        lock (Gate)
        {
            string line = $"{DateTime.Now:yyyy-MM-dd HH:mm:ss.fff} [{Environment.ProcessId}] {message}{Environment.NewLine}";
            if (_path is not null && TryAppend(_path, line))
                return;

            _path = null;
            foreach (Func<string> candidate in new Func<string>[]
            {
                () => Path.Combine(DesktopPaths.DataDirectory, "startup.log"),
                () => Path.Combine(AppContext.BaseDirectory, "startup.log"),
                () => Path.Combine(Path.GetTempPath(), $"RuleRelay-startup-{Environment.ProcessId}.log")
            })
            {
                try
                {
                    string path = candidate();
                    Directory.CreateDirectory(Path.GetDirectoryName(path)!);
                    if (TryAppend(path, line))
                    {
                        _path = path;
                        return;
                    }
                }
                catch (Exception)
                {
                    // Logging must never prevent the application from starting.
                }
            }
        }
    }

    public static void ReportFailure(Exception error)
    {
        if (Interlocked.Exchange(ref _reported, 1) != 0)
            return;

        Write($"程序异常：{error}");
        string detail = error.GetBaseException().Message;
        string logLocation = _path is null ? "无法写入启动日志。" : $"启动日志：{_path}";
        try
        {
            MessageBoxW(IntPtr.Zero, $"RuleRelay 无法正常运行。{Environment.NewLine}{detail}{Environment.NewLine}{Environment.NewLine}{logLocation}",
                "RuleRelay 启动或运行失败", 0x10);
        }
        catch (Exception)
        {
            // The native error dialog is a fallback when WPF itself cannot open a window.
        }
    }

    private static bool TryAppend(string path, string line)
    {
        try
        {
            File.AppendAllText(path, line);
            return true;
        }
        catch (Exception)
        {
            return false;
        }
    }

    [DllImport("user32.dll", CharSet = CharSet.Unicode, ExactSpelling = true)]
    private static extern int MessageBoxW(IntPtr owner, string text, string caption, uint type);
}
