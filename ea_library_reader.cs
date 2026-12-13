using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Linq;
using System.Text;
using System.Threading;
using System.Windows.Automation;
using System.Web.Script.Serialization;

// Reads the signed-in EA app's visible Library through Windows accessibility.
// The only input is whether the user explicitly requested navigation to Library.
internal static class EaLibraryReader
{
    private static readonly HashSet<string> LibraryLabels =
        new HashSet<string>(StringComparer.OrdinalIgnoreCase) {
            "My games", "Mis juegos", "Mes jeux", "Meine Spiele",
            "Meus jogos", "I miei giochi", "Moje gry", "Mijn games",
            "Meine Bibliothek", "My Library", "Mi biblioteca"
        };

    private static string Value(AutomationElement element)
    {
        object value = element.GetCurrentPropertyValue(ValuePattern.ValueProperty, true);
        return value as string ?? "";
    }

    private static bool IsCollectionLink(AutomationElement element)
    {
        Uri uri;
        return Uri.TryCreate(Value(element), UriKind.Absolute, out uri)
            && uri.Scheme == "https" && uri.Host == "pc.ea.com"
            && uri.AbsolutePath.TrimEnd('/').EndsWith("/collection", StringComparison.OrdinalIgnoreCase);
    }

    private static AutomationElement Document(AutomationElement window)
    {
        return window.FindFirst(TreeScope.Descendants,
            new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Document));
    }

    private static List<string> Titles(AutomationElement document)
    {
        var walker = TreeWalker.ControlViewWalker;
        var labels = document.FindAll(TreeScope.Descendants,
            new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Text));
        foreach (AutomationElement label in labels)
        {
            if (!LibraryLabels.Contains((label.Current.Name ?? "").Trim()))
                continue;

            var anchor = label;
            for (int depth = 0; anchor != null && depth < 3; depth++, anchor = walker.GetParent(anchor))
            {
                var titles = new HashSet<string>(StringComparer.OrdinalIgnoreCase);
                var element = walker.GetNextSibling(anchor);
                bool emptyLibrary = false;
                for (int index = 0; element != null && index < 1200; index++, element = walker.GetNextSibling(element))
                {
                    string name = (element.Current.Name ?? "").Trim();
                    var type = element.Current.ControlType;
                    if (type == ControlType.Text && name == "0")
                        emptyLibrary = true;
                    if ((type != ControlType.Group && type != ControlType.Pane) || name.Length < 2 || name.Length > 180)
                        continue;
                    var images = element.FindAll(TreeScope.Descendants,
                        new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Image));
                    if (images.Cast<AutomationElement>().Any(image =>
                        string.Equals((image.Current.Name ?? "").Trim(), name, StringComparison.OrdinalIgnoreCase)))
                        titles.Add(name);
                }
                if (titles.Count != 0 || emptyLibrary)
                    return titles.OrderBy(title => title, StringComparer.OrdinalIgnoreCase).ToList();
            }
        }
        return null;
    }

    private static List<string> ReadLibrary(bool navigate)
    {
        foreach (Process process in Process.GetProcessesByName("EADesktop"))
        {
            using (process)
            {
                if (process.MainWindowHandle == IntPtr.Zero)
                    continue;
                var window = AutomationElement.FromHandle(process.MainWindowHandle);
                var document = Document(window);
                if (document == null)
                    continue;
                var titles = Titles(document);
                if (titles != null || !navigate)
                    return titles;

                var links = document.FindAll(TreeScope.Descendants,
                    new PropertyCondition(AutomationElement.ControlTypeProperty, ControlType.Hyperlink));
                var library = links.Cast<AutomationElement>().FirstOrDefault(IsCollectionLink)
                    ?? links.Cast<AutomationElement>().FirstOrDefault(e =>
                        new[] { "Library", "Biblioteca", "Bibliothèque", "Bibliothek", "Bibliotheek" }
                            .Contains((e.Current.Name ?? "").Trim(), StringComparer.OrdinalIgnoreCase));
                object invoke;
                if (library == null || !library.TryGetCurrentPattern(InvokePattern.Pattern, out invoke))
                    continue;
                ((InvokePattern)invoke).Invoke();
                for (int attempt = 0; attempt < 16; attempt++)
                {
                    Thread.Sleep(350);
                    document = Document(window);
                    titles = document == null ? null : Titles(document);
                    if (titles != null)
                        return titles;
                }
            }
        }
        return null;
    }

    [MTAThread]
    private static void Main(string[] args)
    {
        Console.OutputEncoding = new UTF8Encoding(false);
        try
        {
            var titles = ReadLibrary(args.Length == 1 && args[0] == "--library");
            Console.Write(new JavaScriptSerializer().Serialize(titles));
        }
        catch (ElementNotAvailableException)
        {
            Console.Write("null");
        }
        catch (InvalidOperationException)
        {
            Console.Write("null");
        }
    }
}
