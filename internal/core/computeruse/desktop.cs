// Compiled by Windows PowerShell 5.1 against desktop .NET Framework.
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.Drawing.Imaging;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Automation;

public class AlcoveDesktop {
    public class App {
        public int pid { get; set; }
        public string name { get; set; }
        public string path { get; set; }
        public string start { get; set; }
    }
    public class Args {
        public long windowId { get; set; }
        public int windowIndex { get; set; }
        public int maxElements { get; set; }
        public bool noScreenshot { get; set; }
        public string query { get; set; }
        public string @ref { get; set; }
        public string fromRef { get; set; }
        public string toRef { get; set; }
        public int x { get; set; }
        public int y { get; set; }
        public int fromX { get; set; }
        public int fromY { get; set; }
        public int toX { get; set; }
        public int toY { get; set; }
        public int clickCount { get; set; }
        public string mouseButton { get; set; }
        public int pages { get; set; }
        public string direction { get; set; }
        public string key { get; set; }
        public string text { get; set; }
        public string value { get; set; }
    }
    public string tool { get; set; }
    public App target { get; set; }
    public Args args { get; set; }

    struct Rect { public int left, top, right, bottom; }
    delegate bool VisitWindow(IntPtr h, IntPtr data);
    [DllImport("user32.dll")] static extern bool EnumWindows(VisitWindow f, IntPtr data);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr h);
    [DllImport("user32.dll")] static extern bool IsIconic(IntPtr h);
    [DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr h, out Rect r);
    [DllImport("user32.dll")] static extern int GetWindowThreadProcessId(IntPtr h, out int pid);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetWindowText(IntPtr h, StringBuilder s, int n);
    [DllImport("user32.dll")] static extern bool PrintWindow(IntPtr h, IntPtr dc, uint flags);
    [DllImport("user32.dll")] static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] static extern IntPtr GetAncestor(IntPtr h, int flag);
    [DllImport("user32.dll")] static extern IntPtr WindowFromPoint(Point p);
    [DllImport("user32.dll")] static extern bool GetCursorPos(out Point p);
    [DllImport("user32.dll")] static extern bool SetCursorPos(int x, int y);
    [DllImport("user32.dll")] static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);

    [StructLayout(LayoutKind.Sequential)]
    struct Mouse { public int x, y, data; public uint flags, time; public UIntPtr extra; }
    [StructLayout(LayoutKind.Sequential)]
    struct Key { public ushort vk, scan; public uint flags, time; public UIntPtr extra; }
    [StructLayout(LayoutKind.Explicit)]
    struct Event { [FieldOffset(0)] public Mouse mouse; [FieldOffset(0)] public Key key; }
    struct Input { public uint type; public Event ev; }
    [DllImport("user32.dll")] static extern uint SendInput(uint n, Input[] events, int size);

    sealed class Refused : Exception { public Refused(string msg) : base(msg) {} }
    const string changed = "应用、窗口或元素已变化，请刷新授权并重新读取状态";
    const string denied = "无法访问目标，请检查窗口、权限级别和当前桌面";
    const string focus = "请先将目标窗口置于前台，避免遮挡并确认输入焦点";
    IntPtr handle;
    Rect bounds;
    AutomationElement root;
    int visited;
    bool truncated;
    List<object> nodes = new List<object>();
    Dictionary<string,AutomationElement> refs = new Dictionary<string,AutomationElement>();

    static int Owner(IntPtr h) {
        int pid;
        GetWindowThreadProcessId(h, out pid);
        return pid;
    }
    static string Title(IntPtr h) {
        var buf = new StringBuilder(1024);
        GetWindowText(h,buf,buf.Capacity);
        return buf.ToString();
    }
    static App Identify(int id) {
        using (var p = Process.GetProcessById(id)) {
            return new App { pid=id, name=p.ProcessName, path=p.MainModule.FileName,
                start=p.StartTime.ToUniversalTime().Ticks.ToString() };
        }
    }
    static bool Protected(string title) {
        return Regex.IsMatch(title, @"1password|bitwarden|keepass|dashlane|lastpass|proton pass|password manager|密码管理|系统设置",
            RegexOptions.IgnoreCase | RegexOptions.CultureInvariant);
    }
    void Verify() {
        var actual = Identify(target.pid);
        if (actual.start!=target.start || actual.path!=target.path || actual.name!=target.name ||
            (handle!=IntPtr.Zero && (Owner(handle)!=target.pid || !IsWindowVisible(handle) ||
            IsIconic(handle) || Protected(Title(handle))))) throw new Refused(changed);
    }
    static bool Sensitive(AutomationElement e) {
        var c = e.Current;
        return c.IsPassword || Regex.IsMatch(c.Name+" "+c.AutomationId+" "+c.ClassName,
            @"password|passcode|verification code|one.time code|密码|验证码",RegexOptions.IgnoreCase);
    }
    void Check(AutomationElement item) {
        if (item==null || item.Current.ProcessId!=target.pid || Sensitive(item) || !item.Current.IsEnabled)
            throw new Refused(changed);
        for (int n=0; item!=null && n<34; n++) {
            if (Automation.Compare(item,root)) return;
            item=TreeWalker.ControlViewWalker.GetParent(item);
        }
        throw new Refused(changed);
    }
    static string Clip(string text) { return text.Length>512 ? text.Substring(0,512) : text; }
    void Walk(AutomationElement item, int depth) {
        if (++visited>500 || depth>=32) { truncated=true; return; }
        var c=item.Current;
        if (c.ProcessId!=target.pid) return;
        string role=c.ControlType.ProgrammaticName;
        if (Sensitive(item)) {
            nodes.Add(new { depth, role, redacted=true });
            return;
        }
        string name=c.Name ?? "", value="";
        object pattern;
        if (item.TryGetCurrentPattern(ValuePattern.Pattern,out pattern))
            value=Clip(((ValuePattern)pattern).Current.Value ?? "");
        string signature=target.start+":"+handle+":"+String.Join(",",item.GetRuntimeId())+":"+role+":"+c.AutomationId+":"+name;
        string id;
        using (var hash=SHA256.Create()) {
            id=BitConverter.ToString(hash.ComputeHash(Encoding.UTF8.GetBytes(signature)),0,12).Replace("-","");
        }
        refs[id]=item;
        if (String.IsNullOrEmpty(args.query) || (name+" "+role+" "+value).IndexOf(args.query,StringComparison.OrdinalIgnoreCase)>=0) {
            var r=c.BoundingRectangle;
            object frame=r.IsEmpty ? null : (object)new { x=r.Left-bounds.left, y=r.Top-bounds.top, width=r.Width, height=r.Height };
            nodes.Add(new { depth, role, name=Clip(name), value, @ref=id, enabled=c.IsEnabled, focused=c.HasKeyboardFocus, frame });
        }
        var walker=TreeWalker.ControlViewWalker;
        for (var child=walker.GetFirstChild(item);child!=null;child=walker.GetNextSibling(child)) {
            if (visited>=500 || nodes.Count>=(args.maxElements>0 ? args.maxElements : 500)) {truncated=true; break;}
            Walk(child,depth+1);
        }
    }
    AutomationElement Lookup(string id) {
        if (id==null) return null;
        AutomationElement e;
        if (!refs.TryGetValue(id,out e)) throw new Refused(changed);
        Check(e);
        return e;
    }

    string Screenshot(int width,int height) {
        if ((long)width*height>32000000) throw new Refused("窗口过大，请缩小后重试");
        Verify();
        using (var bmp=new Bitmap(width,height,PixelFormat.Format24bppRgb)) {
            using (var g=Graphics.FromImage(bmp)) {
                var dc=g.GetHdc();
                try {
                    // Screen copy would disclose other applications covering the target.
                    if (!PrintWindow(handle,dc,2)) throw new Refused("此窗口不支持截图");
                } finally {g.ReleaseHdc(dc);}
            }
            Verify();
            double scale=Math.Min(1.0,1600.0/Math.Max(width,height));
            using (var scaled=new Bitmap(bmp,Math.Max(1,(int)(width*scale)),Math.Max(1,(int)(height*scale))))
            using (var stream=new MemoryStream()) {
                scaled.Save(stream,ImageFormat.Png);
                return Convert.ToBase64String(stream.ToArray());
            }
        }
    }

    void Foreground() {
        Rect now;
        if (GetForegroundWindow()!=handle || Owner(handle)!=target.pid ||
            !GetWindowRect(handle,out now) || !bounds.Equals(now)) throw new Refused(focus);
    }
    void Hit(Point p) {
        Foreground();
        var hit=WindowFromPoint(p);
        if (p.X<bounds.left || p.Y<bounds.top || p.X>=bounds.right || p.Y>=bounds.bottom ||
            GetAncestor(hit,2)!=handle || Owner(hit)!=target.pid) throw new Refused(focus);
        var element=AutomationElement.FromPoint(new System.Windows.Point(p.X,p.Y));
        if (element==null || element.Current.ProcessId!=target.pid || Sensitive(element)) throw new Refused(focus);
    }
    void CheckCursor(Point expected) {
        Point current;
        Foreground();
        if (!GetCursorPos(out current) || current!=expected || GetAncestor(WindowFromPoint(current),2)!=handle)
            throw new Refused(focus);
    }
    Point Position(AutomationElement e,int x,int y) {
        Point p;
        if (e==null) p=new Point(bounds.left+x,bounds.top+y);
        else {
            var r=e.Current.BoundingRectangle;
            if (r.IsEmpty || e.Current.IsOffscreen) throw new Refused(changed);
            p=new Point((int)(r.Left+r.Width/2),(int)(r.Top+r.Height/2));
        }
        Hit(p);
        return p;
    }
    static void Send(params Input[] batch) {
        if (SendInput((uint)batch.Length,batch,Marshal.SizeOf(typeof(Input)))!=batch.Length) throw new Refused(denied);
    }
    static Input MouseEvent(uint flags,int data=0) {
        return new Input {ev=new Event {mouse=new Mouse {flags=flags,data=data}}};
    }
    static Input Keyboard(ushort vk,ushort scan,uint flags) {
        return new Input {type=1,ev=new Event {key=new Key {vk=vk,scan=scan,flags=flags}}};
    }
    void Keys(AutomationElement e) {
        Foreground();
        if (e!=null) e.SetFocus();
        var active=AutomationElement.FocusedElement;
        Check(active);
        if (e!=null && !Automation.Compare(e,active)) throw new Refused(focus);
        if (tool=="type_text") {
            foreach (char ch in args.text) {
                Foreground();
                if (!Automation.Compare(active,AutomationElement.FocusedElement)) throw new Refused(focus);
                Send(Keyboard(0,ch,4),Keyboard(0,ch,6));
            }
            return;
        }
        var codes=new Dictionary<string,ushort> {
            {"CTRL",17},{"CMD",17},{"SHIFT",16},{"ALT",18},{"TAB",9},{"RETURN",13},{"ENTER",13},
            {"SPACE",32},{"BACKSPACE",8},{"ESC",27},{"ESCAPE",27},{"DELETE",46},{"HOME",36},
            {"END",35},{"LEFT",37},{"UP",38},{"RIGHT",39},{"DOWN",40},{"PAGEUP",33},{"PAGEDOWN",34}
        };
        var events=new List<Input>();
        foreach (var part in args.key.ToUpperInvariant().Split('+')) {
            ushort code=part.Length==1 ? (ushort)part[0] : codes[part];
            uint extended=(code>=33 && code<=46) ? 1u : 0u;
            events.Insert(events.Count/2,Keyboard(code,0,extended));
            events.Insert(events.Count/2+1,Keyboard(code,0,extended|2));
        }
        Foreground();
        Send(events.ToArray());
    }

    bool Scroll(AutomationElement e) {
        for (;e!=null;e=TreeWalker.ControlViewWalker.GetParent(e)) {
            object p;
            if (e.Current.ProcessId!=target.pid) throw new Refused(changed);
            if (e.TryGetCurrentPattern(ScrollPattern.Pattern,out p)) {
                var scroll=(ScrollPattern)p;
                bool vertical=args.direction=="up" || args.direction=="down";
                bool forward=args.direction=="right" || args.direction=="down";
                if (vertical ? scroll.Current.VerticallyScrollable : scroll.Current.HorizontallyScrollable) {
                    var amount=forward ? ScrollAmount.LargeIncrement : ScrollAmount.LargeDecrement;
                    for (int i=0;i<Math.Max(1,args.pages);i++)
                        scroll.Scroll(vertical ? ScrollAmount.NoAmount : amount,vertical ? amount : ScrollAmount.NoAmount);
                    return true;
                }
            }
            if (Automation.Compare(e,root)) break;
        }
        return false;
    }
    void Action() {
        var e=Lookup(args.@ref);
        object p;
        Verify();
        if (tool=="set_value") {
            if (e.TryGetCurrentPattern(ValuePattern.Pattern,out p) && !((ValuePattern)p).Current.IsReadOnly)
                ((ValuePattern)p).SetValue(args.value);
            else if (e.TryGetCurrentPattern(RangeValuePattern.Pattern,out p) && !((RangeValuePattern)p).Current.IsReadOnly)
                ((RangeValuePattern)p).SetValue(Double.Parse(args.value,System.Globalization.CultureInfo.InvariantCulture));
            else throw new Refused("该元素不可设值");
            return;
        }
        if (tool=="press_key" || tool=="type_text") { Keys(e); return; }
        if (tool=="click" && e!=null && args.clickCount<=1 && (args.mouseButton==null || args.mouseButton=="left")) {
            if (e.TryGetCurrentPattern(InvokePattern.Pattern,out p)) { ((InvokePattern)p).Invoke(); return; }
            if (e.TryGetCurrentPattern(TogglePattern.Pattern,out p)) { ((TogglePattern)p).Toggle(); return; }
            if (e.TryGetCurrentPattern(SelectionItemPattern.Pattern,out p)) { ((SelectionItemPattern)p).Select(); return; }
        }
        if (tool=="scroll" && Scroll(e)) return;
        Point original;
        if (!GetCursorPos(out original)) throw new Refused(denied);
        Point start=tool=="drag" ? Position(Lookup(args.fromRef),args.fromX,args.fromY) : Position(e,args.x,args.y);
        Point end=tool=="drag" ? Position(Lookup(args.toRef),args.toX,args.toY) : start;
        try {
            if (!SetCursorPos(start.X,start.Y)) throw new Refused(denied);
            Hit(start);
            CheckCursor(start);
            if (tool=="scroll") {
                bool vertical=args.direction=="up" || args.direction=="down";
                int delta=(args.direction=="up" || args.direction=="right" ? 120 : -120)*Math.Max(1,args.pages)*5;
                Send(MouseEvent(vertical ? 0x0800u : 0x1000u,delta));
            } else if (tool=="click") {
                uint down=args.mouseButton=="right" ? 8u : args.mouseButton=="middle" ? 32u : 2u;
                for (int i=0;i<Math.Max(1,args.clickCount);i++) {
                    Hit(start);
                    CheckCursor(start);
                    Send(MouseEvent(down),MouseEvent(down*2));
                    Thread.Sleep(35);
                }
            } else if (tool=="drag") {
                CheckCursor(start);
                Send(MouseEvent(2));
                try {
                    for (int i=1;i<=20;i++) {
                        var next=new Point(start.X+(end.X-start.X)*i/20,start.Y+(end.Y-start.Y)*i/20);
                        Hit(next);
                        if (!SetCursorPos(next.X,next.Y)) throw new Refused(denied);
                        Thread.Sleep(12);
                    }
                } finally { Send(MouseEvent(4)); }
            } else throw new Refused("未知操作");
        } finally { SetCursorPos(original.X,original.Y); }
    }

    object Execute() {
        try { SetThreadDpiAwarenessContext(new IntPtr(-4)); } catch (EntryPointNotFoundException) {}
        if (tool=="list_apps") {
            var apps=new Dictionary<int,App>();
            EnumWindows(delegate(IntPtr w,IntPtr unused) {
                int pid=Owner(w);
                if (IsWindowVisible(w) && !apps.ContainsKey(pid) && Title(w).Length>0) {
                    try { apps.Add(pid,Identify(pid)); } catch (Exception) { /* inaccessible system process */ }
                }
                return true;
            },IntPtr.Zero);
            return new {apps=apps.Values,accessibility=true,screenshots=true};
        }
        Verify();
        var handles=new List<IntPtr>();
        var list=new List<object>();
        EnumWindows(delegate(IntPtr w,IntPtr unused) {
            Rect r;
            if (IsWindowVisible(w) && Owner(w)==target.pid && GetWindowRect(w,out r)) {
                string title=Title(w);
                if (!Protected(title) && r.right>r.left && r.bottom>r.top) {
                    list.Add(new { windowId=w.ToInt64(),windowIndex=list.Count,title,
                        width=r.right-r.left,height=r.bottom-r.top,minimized=IsIconic(w) });
                    handles.Add(w);
                }
            }
            return true;
        },IntPtr.Zero);
        if (tool=="list_windows") return new { data=new {windows=list} };
        int index=args.windowId==0 ? args.windowIndex : handles.IndexOf(new IntPtr(args.windowId));
        if (index<0 || index>=handles.Count) throw new Refused(changed);
        handle=handles[index];
        Verify();
        if (!GetWindowRect(handle,out bounds)) throw new Refused(changed);
        int width=bounds.right-bounds.left, height=bounds.bottom-bounds.top;
        if (width<=0 || height<=0) throw new Refused(changed);
        long windowId=handle.ToInt64();
        if (tool=="screenshot") return new {data=new {windowId,width,height},image=Screenshot(width,height)};
        root=AutomationElement.FromHandle(handle);
        if (root.Current.ProcessId!=target.pid) throw new Refused(changed);
        if (tool=="get_app_state" || args.@ref!=null || args.fromRef!=null) Walk(root,0);
        if (tool=="get_app_state") {
            string image=null, screenshotError=null;
            if (!args.noScreenshot) {
                try {image=Screenshot(width,height);}
                catch (Refused ex) {screenshotError=ex.Message;}
            }
            Verify();
            return new {data=new {windowId,width,height,elements=nodes,truncated,screenshotError},image};
        }
        Action();
        return new { data=new {windowId,sent=true} };
    }

    public static string Run(string request) {
        var json=new JavaScriptSerializer {MaxJsonLength=16*1024*1024};
        try { return json.Serialize(json.Deserialize<AlcoveDesktop>(request).Execute()); }
        catch (Refused e) { return json.Serialize(new {error=e.Message}); }
        catch (Exception) { return json.Serialize(new {error=denied}); }
    }
}
