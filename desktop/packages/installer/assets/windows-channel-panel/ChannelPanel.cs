using System;
using System.Collections.Generic;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.IO;
using System.Runtime.InteropServices;
using System.Text.RegularExpressions;
using System.Threading;
using System.Web.Script.Serialization;
using System.Windows.Forms;

// Credential-free presentation process. Only its spawning runtime owns stdin;
// stdout carries fixed choice/retry/dismiss messages, never arbitrary commands.
public sealed class ChannelView {
    public string Id { get; set; } public string Name { get; set; }
    public bool Selectable { get; set; } public bool Selected { get; set; }
    public string Count { get; set; } public string Capacity { get; set; }
    public string Reason { get; set; } public string DescriptionHtml { get; set; }
    public double Utilization { get; set; }
}
public sealed class PanelView {
    public int Intent { get; set; } public bool Visible { get; set; }
    public string Session { get; set; } public string Level { get; set; }
    public string Status { get; set; } public string Budget { get; set; }
    public string NextSlot { get; set; } public string Error { get; set; }
    public string NoticeTitle { get; set; } public string NoticeHtml { get; set; }
    public string IllustrationPng { get; set; } public string Selected { get; set; }
    public bool CanChoose { get; set; } public bool Busy { get; set; }
    public List<ChannelView> Channels { get; set; }
}

// The official update window must survive the Electron desktop process.  It
// reads the updater's durable state file and writes only bounded marker files;
// the privileged installer remains the sole owner of the update transaction.
public sealed class OfficialCodexUpdatePanel : Form {
    readonly string statePath, root, token;
    readonly long launchedAtUnixMs;
    readonly JavaScriptSerializer json = new JavaScriptSerializer { MaxJsonLength=4*1024*1024, RecursionLimit=24 };
    readonly System.Windows.Forms.Timer refresh = new System.Windows.Forms.Timer();
    readonly Label status = new Label(), detail = new Label(), percentage = new Label();
    readonly ProgressBar progress = new ProgressBar(), downloadProgress = new ProgressBar(), preparationProgress = new ProgressBar();
    readonly Label downloadLabel = new Label(), preparationLabel = new Label();
    readonly Button cancel = new Button(), primary = new Button();
    bool confirmed, terminal, allowingClose;
    int downloadPercentShown;
    int displayedPhase=-1;

    public string PrimaryText { get { return primary.Text; } }
    public bool PrimaryEnabled { get { return primary.Enabled; } }
    public string StatusText { get { return status.Text; } }
    public bool Confirmed { get { return confirmed; } }

    public OfficialCodexUpdatePanel(string updateStatePath, string userRoot, string confirmationToken, long launchTime) {
        statePath=Path.GetFullPath(updateStatePath);root=Path.GetFullPath(userRoot);token=confirmationToken;launchedAtUnixMs=launchTime;
        Text="\u5b98\u65b9 Codex \u66f4\u65b0";FormBorderStyle=FormBorderStyle.FixedDialog;ShowInTaskbar=true;
        StartPosition=FormStartPosition.CenterScreen;AutoScaleMode=AutoScaleMode.Dpi;BackColor=Color.White;
        ForeColor=Color.FromArgb(23,32,51);Font=new Font("Microsoft YaHei UI",9);ClientSize=new Size(560,310);
        MaximizeBox=false;MinimizeBox=true;

        var title=new Label {Text="\u5b98\u65b9 Codex \u66f4\u65b0",AutoSize=true,Location=new Point(28,28),Font=new Font("Microsoft YaHei UI",18,FontStyle.Bold),ForeColor=ForeColor};
        title.Disposed+=delegate {title.Font.Dispose();};Controls.Add(title);
        status.AutoSize=true;status.Location=new Point(28,91);status.Font=new Font("Microsoft YaHei UI",11);status.ForeColor=ForeColor;Controls.Add(status);
        ConfigureProgress(downloadProgress,downloadLabel,112,"下载");
        ConfigureProgress(preparationProgress,preparationLabel,112,"准备");
        ConfigureProgress(progress,percentage,112,"更新");
        ShowPhase(0);
        detail.SetBounds(28,174,504,45);detail.AutoEllipsis=true;detail.ForeColor=Color.FromArgb(102,112,133);Controls.Add(detail);
        cancel.SetBounds(350,235,82,40);cancel.Text="\u53d6\u6d88";cancel.FlatStyle=FlatStyle.Flat;cancel.Click+=delegate {CancelAndClose();};Controls.Add(cancel);
        primary.SetBounds(442,235,90,40);primary.FlatStyle=FlatStyle.Flat;primary.FlatAppearance.BorderSize=0;primary.BackColor=Color.FromArgb(37,99,235);primary.ForeColor=Color.White;
        primary.Click+=delegate {ConfirmOrClose();};Controls.Add(primary);

        refresh.Interval=300;refresh.Tick+=delegate {RefreshFromState();};refresh.Start();
        FormClosing+=OnFormClosing;
        Shown+=delegate {Activate();RefreshFromState();};
        SetLoading();
    }

    static string Marker(string rootPath,string kind,string value) {return Path.Combine(rootPath,".official-codex-update-"+kind+"-"+value);}
    static string Value(Dictionary<string,object> state,string key) {object value;return state!=null&&state.TryGetValue(key,out value)&&value!=null?Convert.ToString(value,System.Globalization.CultureInfo.InvariantCulture):"";}
    static double? Number(Dictionary<string,object> state,string key) {double value;return Double.TryParse(Value(state,key),System.Globalization.NumberStyles.Float,System.Globalization.CultureInfo.InvariantCulture,out value)?(double?)value:null;}
    static string Clamp(string value,int maximum) {if(String.IsNullOrWhiteSpace(value))return "";value=value.Trim();return value.Length<=maximum?value:value.Substring(0,maximum)+"\u2026";}
    Dictionary<string,object> ReadState() {
        try {
            var info=new FileInfo(statePath);if(!info.Exists||info.Length<=0||info.Length>4*1024*1024)return null;
            long modified=(long)(info.LastWriteTimeUtc-new DateTime(1970,1,1,0,0,0,DateTimeKind.Utc)).TotalMilliseconds;
            if(modified+1000<launchedAtUnixMs)return null;
            return json.DeserializeObject(File.ReadAllText(statePath)) as Dictionary<string,object>;
        } catch {return null;}
    }
    void SetLoading() {
        status.Text="\u52a0\u8f7d\u4e2d";detail.Text="\u6b63\u5728\u68c0\u67e5\u66f4\u65b0\u4fe1\u606f\u2026";
        SetProgress(progress.Value);
        primary.Text="\u52a0\u8f7d\u4e2d";primary.Enabled=false;cancel.Enabled=!confirmed;cancel.Visible=!confirmed;
    }
    void ConfigureProgress(ProgressBar bar,Label label,int y,string name) {
        label.SetBounds(28,y,504,20);
        bar.SetBounds(28,y+23,504,16);bar.Style=ProgressBarStyle.Continuous;bar.MarqueeAnimationSpeed=0;
        SetPhaseProgress(bar,label,name,0);
    }
    void ShowPhase(int phase) {
        if(phase<=displayedPhase)return;
        SuspendLayout();
        foreach(Control control in new Control[]{downloadProgress,downloadLabel,preparationProgress,preparationLabel,progress,percentage})Controls.Remove(control);
        displayedPhase=phase;
        Controls.Add(phase==0?downloadLabel:phase==1?preparationLabel:percentage);
        Controls.Add(phase==0?downloadProgress:phase==1?preparationProgress:progress);
        ResumeLayout();
    }
    protected override void Dispose(bool disposing) {
        if(disposing){refresh.Dispose();foreach(Control control in new Control[]{downloadProgress,downloadLabel,preparationProgress,preparationLabel,progress,percentage})control.Dispose();}
        base.Dispose(disposing);
    }
    static void SetPhaseProgress(ProgressBar bar,Label label,string name,int value) {
        int next=Math.Max(bar.Value,Math.Max(0,Math.Min(100,value)));
        if(bar.Value!=next)bar.Value=next;
        label.Text=name+" "+next+"%";bar.AccessibleName=label.Text;
    }
    void SetProgress(int value) {SetPhaseProgress(progress,percentage,"更新",value);}
    void SetDownload(int value) {SetPhaseProgress(downloadProgress,downloadLabel,"下载",value);}
    void SetPreparation(int value) {SetPhaseProgress(preparationProgress,preparationLabel,"准备",value);}
    static string InstallStage(string stage) {
        switch(stage) {
            case "locate": return "已定位新版主体，正在准备安装";
            case "codex-detected": case "patch": return "正在应用主体适配";
            case "preflight-close": return "正在确认旧主体已关闭";
            case "watcher-takeover": return "正在接管更新服务";
            case "writable-preflight": case "prepare": return "正在准备安装目录";
            case "shortcuts": return "正在更新启动入口";
            case "runtime": return "正在完成组件部署";
            case "asar-patch": return "正在写入主体适配";
            case "watcher": return "正在验证服务与最终安装状态";
            default: return "正在替换并验证官方 Codex…";
        }
    }
    public void RefreshFromState() {
        var state=ReadState();if(state==null){if(!confirmed)SetLoading();return;}
        string phase=Value(state,"status"), stateToken=Value(state,"confirmationToken");
        if(confirmed&&phase=="checking")return;
        bool exactPrepared=phase=="prepared"&&stateToken==token;
        if(!confirmed&&!exactPrepared&&phase!="checking"&&phase!="updated"&&phase!="failed"&&phase!="skipped-running"){SetLoading();return;}
        string error=Clamp(Value(state,"error"),500), version=Clamp(Value(state,"latestVersion"),80);
        double? downloaded=Number(state,"downloadedBytes"), total=Number(state,"totalBytes"), percent=Number(state,"downloadPercent");
        string sizes=downloaded.HasValue&&total.HasValue&&total.Value>0
            ?String.Format(System.Globalization.CultureInfo.InvariantCulture,"{0:0} / {1:0} MB",downloaded.Value/1048576,total.Value/1048576)
            :downloaded.HasValue?String.Format(System.Globalization.CultureInfo.InvariantCulture,"已下载 {0:0} MB · 等待总大小",downloaded.Value/1048576):"";
        if(phase=="checking") {
            status.Text=downloaded.HasValue?"\u4e0b\u8f7d\u4e2d\uff0c\u8bf7\u7a0d\u540e":"\u52a0\u8f7d\u4e2d";
            detail.Text=String.IsNullOrEmpty(sizes)?"\u6b63\u5728\u51c6\u5907\u4e0b\u8f7d\u2026":sizes;
            if(total.HasValue&&total.Value>0&&downloaded.HasValue)percent=Math.Min(100,Math.Floor(downloaded.Value*100/total.Value));
            if(percent.HasValue){downloadPercentShown=Math.Max(downloadPercentShown,(int)Math.Min(100,percent.Value));SetDownload(downloadPercentShown);}else SetProgress(progress.Value);
            double? preparation=Number(state,"preparationPercent");
            if(downloadPercentShown>=100||preparation.HasValue)ShowPhase(1);
            if(preparation.HasValue)SetPreparation((int)Math.Min(100,preparation.Value));
            if(percent.HasValue&&percent.Value>=100){status.Text="正在准备更新包";detail.Text="下载已完成 · 正在校验、解压并准备安装目录";}
            else if(percent.HasValue)detail.Text=sizes+" · 下载 "+downloadPercentShown+"%";
            primary.Text=percent.HasValue&&percent.Value>=100?"准备中":downloaded.HasValue?"\u4e0b\u8f7d\u4e2d\uff0c\u8bf7\u7a0d\u540e":"\u52a0\u8f7d\u4e2d";primary.Enabled=false;cancel.Enabled=true;cancel.Visible=true;return;
        }
        if(exactPrepared&&!confirmed) {
            ShowPhase(1);
            status.Text="更新包已准备好，等待安装";detail.Text=String.IsNullOrEmpty(version)?"\u66f4\u65b0\u5305\u5df2\u51c6\u5907\u5b8c\u6210":"\u76ee\u6807\u7248\u672c\uff1a"+version;
            SetDownload(100);SetPreparation(100);SetProgress(0);primary.Text="\u5f00\u59cb\u66f4\u65b0";primary.Enabled=true;cancel.Enabled=true;cancel.Visible=true;return;
        }
        if(phase=="repair-pending"||confirmed&&phase=="prepared") {
            ShowPhase(2);
            if(phase=="repair-pending"&&!String.IsNullOrEmpty(error)) {
                terminal=true;status.Text="\u66f4\u65b0\u5c1a\u672a\u5b8c\u6210";detail.Text=error;
                SetProgress(progress.Value);primary.Text="\u5173\u95ed";primary.Enabled=true;cancel.Visible=false;return;
            }
            status.Text=phase=="prepared"?"\u6b63\u5728\u5173\u95ed Codex":"\u6b63\u5728\u5b89\u88c5\u66f4\u65b0\uff0c\u8bf7\u7a0d\u540e";
            detail.Text=phase=="prepared"?"\u5df2\u786e\u8ba4\u66f4\u65b0\uff0c\u8fdb\u5ea6\u7a97\u53e3\u5c06\u7ee7\u7eed\u4fdd\u7559\u3002":"\u6b63\u5728\u66ff\u6362\u5e76\u9a8c\u8bc1\u5b98\u65b9 Codex\u2026";
            double? installation=Number(state,"progressPercent");
            if(phase=="repair-pending")detail.Text=InstallStage(Value(state,"progressStage"));
            SetDownload(100);SetPreparation(100);SetProgress(installation.HasValue?(int)Math.Min(99,installation.Value):0);primary.Text="\u66f4\u65b0\u4e2d\uff0c\u8bf7\u7a0d\u540e";primary.Enabled=false;cancel.Enabled=false;cancel.Visible=false;return;
        }
        if(phase=="updated") {
            ShowPhase(2);
            terminal=true;status.Text="\u66f4\u65b0\u5b8c\u6210";detail.Text=String.IsNullOrEmpty(version)?"\u5b98\u65b9 Codex \u5df2\u66f4\u65b0\u3002":"\u5df2\u66f4\u65b0\u5230\uff1a"+version;
            SetDownload(100);SetPreparation(100);SetProgress(100);primary.Text="\u5b8c\u6210";primary.Enabled=true;cancel.Visible=false;return;
        }
        if(phase=="failed"||phase=="skipped-running") {
            terminal=true;status.Text="\u66f4\u65b0\u5931\u8d25";detail.Text=String.IsNullOrEmpty(error)?"\u8bf7\u67e5\u770b\u66f4\u65b0\u65e5\u5fd7\u540e\u91cd\u8bd5\u3002":error;
            SetProgress(progress.Value);primary.Text="\u5173\u95ed";primary.Enabled=true;cancel.Visible=false;return;
        }
        if(confirmed){status.Text="\u6b63\u5728\u66f4\u65b0\uff0c\u8bf7\u7a0d\u540e";primary.Text="\u66f4\u65b0\u4e2d\uff0c\u8bf7\u7a0d\u540e";primary.Enabled=false;cancel.Visible=false;}
    }
    void ConfirmOrClose() {
        if(terminal){allowingClose=true;Close();return;}
        var state=ReadState();if(confirmed||state==null||Value(state,"status")!="prepared"||Value(state,"confirmationToken")!=token){RefreshFromState();return;}
        try {
            File.WriteAllText(Marker(root,"confirm",token),"confirm\n");
            File.WriteAllText(Marker(root,"ui-accepted",token),"accepted\n");
            confirmed=true;status.Text="\u6b63\u5728\u5173\u95ed Codex";detail.Text="\u5df2\u786e\u8ba4\u66f4\u65b0\uff0c\u8fdb\u5ea6\u7a97\u53e3\u5c06\u7ee7\u7eed\u4fdd\u7559\u3002";
            ShowPhase(2);
            SetProgress(progress.Value);primary.Text="\u66f4\u65b0\u4e2d\uff0c\u8bf7\u7a0d\u540e";primary.Enabled=false;cancel.Enabled=false;cancel.Visible=false;
        } catch(Exception error) {status.Text="\u65e0\u6cd5\u5f00\u59cb\u66f4\u65b0";detail.Text=Clamp(error.Message,500);primary.Enabled=true;}
    }
    void CancelAndClose() {if(confirmed)return;try{File.WriteAllText(Marker(root,"cancel",token),"cancel\n");}catch{}allowingClose=true;Close();}
    void OnFormClosing(object sender,FormClosingEventArgs e) {
        if(allowingClose||terminal)return;
        if(confirmed&&e.CloseReason==CloseReason.UserClosing){e.Cancel=true;return;}
        if(confirmed)return;
        try{File.WriteAllText(Marker(root,"cancel",token),"cancel\n");}catch{}
    }
    public static void RunSelfTest() {
        string temp=Path.Combine(Path.GetTempPath(),"codex-update-panel-"+Guid.NewGuid().ToString("N"));Directory.CreateDirectory(temp);
        string state=Path.Combine(temp,"state.json"), testToken=Guid.NewGuid().ToString("D");
        try {
            var form=new OfficialCodexUpdatePanel(state,temp,testToken,(long)(DateTime.UtcNow-new DateTime(1970,1,1,0,0,0,DateTimeKind.Utc)).TotalMilliseconds);
            form.RefreshFromState();if(form.PrimaryEnabled||form.PrimaryText!="\u52a0\u8f7d\u4e2d")throw new InvalidDataException("loading action was enabled");
            form.AssertDisplayedPhase(0);
            if(form.progress.Style!=ProgressBarStyle.Continuous||form.progress.Value!=0)throw new InvalidDataException("loading must hold zero, never marquee");
            File.WriteAllText(state,"{\"status\":\"checking\",\"downloadedBytes\":1048576,\"totalBytes\":4194304,\"downloadPercent\":25}");form.RefreshFromState();
            if(form.PrimaryEnabled||form.PrimaryText!="\u4e0b\u8f7d\u4e2d\uff0c\u8bf7\u7a0d\u540e")throw new InvalidDataException("download action was enabled");
            if(form.downloadProgress.Value!=25||form.progress.Value!=0)throw new InvalidDataException("download byte percentage must be independent");
            File.WriteAllText(state,"{\"status\":\"checking\",\"downloadPercent\":10}");form.RefreshFromState();
            if(form.downloadProgress.Value!=25)throw new InvalidDataException("download retry moved progress backwards");
            File.WriteAllText(state,"{\"status\":\"checking\"}");form.RefreshFromState();
            if(form.downloadProgress.Value!=25||form.progress.Style!=ProgressBarStyle.Continuous)throw new InvalidDataException("unknown length/reset must hold progress");
            File.WriteAllText(state,"{\"status\":\"checking\",\"downloadPercent\":100,\"preparationPercent\":25}");form.RefreshFromState();
            if(form.downloadProgress.Value!=100||form.preparationProgress.Value!=25||form.progress.Value!=0)throw new InvalidDataException("three phases not independent");
            form.AssertDisplayedPhase(1);
            File.WriteAllText(state,"{\"status\":\"checking\",\"downloadPercent\":100,\"preparationPercent\":65}");form.RefreshFromState();
            File.WriteAllText(state,"{\"status\":\"checking\",\"preparationPercent\":10}");form.RefreshFromState();
            if(form.preparationProgress.Value!=65)throw new InvalidDataException("preparation moved backwards");
            form.AssertDisplayedPhase(1);
            File.WriteAllText(state,"{\"status\":\"prepared\",\"confirmationToken\":\"stale-stale-stale-stale\"}");form.RefreshFromState();if(form.PrimaryEnabled)throw new InvalidDataException("stale attempt was enabled");
            File.WriteAllText(state,"{\"status\":\"prepared\",\"confirmationToken\":\""+testToken+"\",\"latestVersion\":\"26.999.1\"}");form.RefreshFromState();
            if(!form.PrimaryEnabled||form.PrimaryText!="\u5f00\u59cb\u66f4\u65b0")throw new InvalidDataException("prepared action was not enabled");
            if(form.downloadProgress.Value!=100||form.preparationProgress.Value!=100||form.progress.Value!=0)throw new InvalidDataException("prepared must show download100 preparation100 update0");
            form.AssertDisplayedPhase(1);
            form.ConfirmOrClose();if(!form.Confirmed||form.IsDisposed)throw new InvalidDataException("panel closed after confirmation");
            form.AssertDisplayedPhase(2);
            File.WriteAllText(state,"{\"status\":\"checking\",\"downloadPercent\":20}");form.RefreshFromState();form.AssertDisplayedPhase(2);
            if(!File.Exists(Marker(temp,"confirm",testToken))||!File.Exists(Marker(temp,"ui-accepted",testToken)))throw new InvalidDataException("confirmation markers missing");
            File.WriteAllText(state,"{\"status\":\"repair-pending\"}");form.RefreshFromState();if(form.PrimaryEnabled||form.IsDisposed)throw new InvalidDataException("install progress did not remain visible");
            if(form.progress.Value!=0||form.downloadProgress.Value!=100||form.preparationProgress.Value!=100)throw new InvalidDataException("confirmation reset completed phases");
            File.WriteAllText(state,"{\"status\":\"repair-pending\",\"progressPercent\":85,\"progressStage\":\"asar-patch\"}");form.RefreshFromState();
            if(form.progress.Value!=85)throw new InvalidDataException("repair milestones not rendered");
            File.WriteAllText(state,"{\"status\":\"repair-pending\",\"progressPercent\":65}");form.RefreshFromState();
            if(form.progress.Value!=85)throw new InvalidDataException("repair resumed backwards");
            File.WriteAllText(state,"{\"status\":\"repair-pending\",\"activationRepairPending\":true,\"error\":\"EPERM runtime replacement\"}");form.RefreshFromState();
            if(!form.PrimaryEnabled||form.PrimaryText!="\u5173\u95ed"||form.detail.Text!="EPERM runtime replacement"||form.progress.Style==ProgressBarStyle.Marquee)throw new InvalidDataException("deferred repair error remained an endless installing animation");
            File.WriteAllText(state,"{\"status\":\"updated\",\"latestVersion\":\"26.999.1\"}");form.RefreshFromState();if(!form.PrimaryEnabled||form.PrimaryText!="\u5b8c\u6210")throw new InvalidDataException("terminal action missing");
            if(form.progress.Value!=100||form.percentage.Text!="更新 100%")throw new InvalidDataException("verified completion must display100");
            form.AssertDisplayedPhase(2);
            form.Dispose();Console.WriteLine("official-update-panel/v1:passed");
        } finally {try{Directory.Delete(temp,true);}catch{}}
    }
    void AssertDisplayedPhase(int expected) {
        int count=0;foreach(Control control in Controls)if(control is ProgressBar)count++;
        if(count!=1||displayedPhase!=expected)throw new InvalidDataException("only the current phase may be mounted");
        if(!Controls.Contains(expected==0?downloadProgress:expected==1?preparationProgress:progress)||!Controls.Contains(expected==0?downloadLabel:expected==1?preparationLabel:percentage))throw new InvalidDataException("visible phase differs from its label");
    }
}

public sealed class RichRun { public string Text; public Color Color, Background; public FontStyle Style; }
public sealed class RichFlow : Control {
    sealed class Glyph {public string Text;public Point Position;public Size Size;public RichRun Run;}
    readonly List<Glyph> glyphs=new List<Glyph>();
    readonly Dictionary<FontStyle,Font> fonts=new Dictionary<FontStyle,Font>();
    public RichFlow(List<RichRun> runs,int width,Font font) {
        Width=width;Font=font;BackColor=Color.White;DoubleBuffered=true;Margin=new Padding(0,4,0,8);
        using(var bitmap=new Bitmap(1,1))using(var measure=Graphics.FromImage(bitmap)) {
        int x=0,y=0,line=(int)Math.Ceiling(font.GetHeight(measure))+4;
        var measurements=new Dictionary<string,Size>();
        foreach(var run in runs) {
            Font styled;if(!fonts.TryGetValue(run.Style,out styled)){styled=new Font(font,run.Style);fonts[run.Style]=styled;}
            var elements=System.Globalization.StringInfo.GetTextElementEnumerator(run.Text);
            while(elements.MoveNext()) {
                string value=elements.GetTextElement();if(value=="\r")continue;
                if(value=="\n"){x=0;y+=line;continue;}
                Size size;string key=((int)run.Style)+":"+value;
                if(!measurements.TryGetValue(key,out size)){var extent=measure.MeasureString(value,styled,Int32.MaxValue,StringFormat.GenericTypographic);size=new Size((int)Math.Ceiling(extent.Width),line);measurements[key]=size;}
                if(x+size.Width>width&&x>0){x=0;y+=line;}
                glyphs.Add(new Glyph{Text=value,Position=new Point(x,y),Size=new Size(size.Width,line),Run=run});x+=size.Width;
            }
        }
        Height=Math.Max(line,y+(x>0?line:0));
        }
    }
    protected override void OnPaint(PaintEventArgs e) {
        base.OnPaint(e);
        foreach(var glyph in glyphs) {
            if(glyph.Position.Y+glyph.Size.Height<e.ClipRectangle.Top||glyph.Position.Y>e.ClipRectangle.Bottom)continue;
            using(var brush=new SolidBrush(glyph.Run.Background))e.Graphics.FillRectangle(brush,new Rectangle(glyph.Position,glyph.Size));
            TextRenderer.DrawText(e.Graphics,glyph.Text,fonts[glyph.Run.Style],glyph.Position,glyph.Run.Color,TextFormatFlags.NoPadding|TextFormatFlags.NoPrefix|TextFormatFlags.SingleLine);
        }
    }
    protected override void Dispose(bool disposing){if(disposing)foreach(var font in fonts.Values)font.Dispose();base.Dispose(disposing);}
}

// Native painted scrollbar: no system gutter or arrow buttons. The content is
// moved inside a clipped viewport so child controls keep normal focus behavior.
public sealed class ChannelViewport : Panel, IMessageFilter {
    public readonly FlowLayoutPanel Content=new FlowLayoutPanel();
    readonly ScrollThumb thumb;
    int offset;
    public int ScrollOffset {get{return offset;}}
    public int MaxOffset {get{return Math.Max(0,Content.Height-ClientSize.Height);}}
    public ChannelViewport() {
        DoubleBuffered=true;AutoScroll=false;TabStop=false;
        Content.FlowDirection=FlowDirection.TopDown;Content.WrapContents=false;
        Content.AutoSize=true;Content.AutoSizeMode=AutoSizeMode.GrowAndShrink;
        Content.Padding=new Padding(16);Content.Margin=Padding.Empty;
        thumb=new ScrollThumb(this);Controls.Add(Content);Controls.Add(thumb);
        Content.SizeChanged+=delegate{RefreshScroll();};
        ObserveFocus(Content);
        Application.AddMessageFilter(this);
    }
    protected override void OnResize(EventArgs e) {
        base.OnResize(e);if(thumb==null)return;
        Content.MaximumSize=new Size(Math.Max(1,ClientSize.Width-12),0);
        Content.MinimumSize=new Size(Math.Max(1,ClientSize.Width-12),0);
        thumb.SetBounds(ClientSize.Width-12,6,10,Math.Max(1,ClientSize.Height-12));
        RefreshScroll();
    }
    public void ScrollTo(int value) {offset=Math.Max(0,Math.Min(MaxOffset,value));Content.Top=-offset;thumb.Invalidate();}
    public void RefreshScroll() {ScrollTo(offset);thumb.Visible=MaxOffset>0;thumb.BringToFront();}
    void ObserveFocus(Control control) {
        control.Enter+=delegate {if(control==Content)return;var bounds=RectangleToClient(control.RectangleToScreen(control.ClientRectangle));if(bounds.Top<0)ScrollTo(offset+bounds.Top-8);else if(bounds.Bottom>ClientSize.Height)ScrollTo(offset+bounds.Bottom-ClientSize.Height+8);};
        control.ControlAdded+=delegate(object sender,ControlEventArgs e){ObserveFocus(e.Control);};
        foreach(Control child in control.Controls)ObserveFocus(child);
    }
    public bool PreFilterMessage(ref Message message) {
        if(message.Msg!=0x020A||!Visible||!ClientRectangle.Contains(PointToClient(Cursor.Position)))return false;
        var target=Control.FromHandle(message.HWnd);
        if(target==null||(target!=this&&!Contains(target)))return false;
        int delta=(short)((message.WParam.ToInt64()>>16)&0xffff);
        int step=SystemInformation.MouseWheelScrollLines<0?ClientSize.Height:SystemInformation.MouseWheelScrollLines*24;
        ScrollTo(offset-delta*step/120);return true;
    }
    public bool ScrollKey(Keys key) {
        switch(key){case Keys.PageDown:ScrollTo(offset+ClientSize.Height-40);return true;
        case Keys.PageUp:ScrollTo(offset-ClientSize.Height+40);return true;
        case Keys.Home:ScrollTo(0);return true;case Keys.End:ScrollTo(MaxOffset);return true;default:return false;}
    }
    protected override void Dispose(bool disposing){if(disposing)Application.RemoveMessageFilter(this);base.Dispose(disposing);}
    sealed class ScrollThumb : Control {
        readonly ChannelViewport viewport;bool hot,dragging;int dragY,dragOffset;
        public ScrollThumb(ChannelViewport owner){viewport=owner;DoubleBuffered=true;TabStop=false;Cursor=Cursors.Hand;AccessibleName="会话通道滚动条";AccessibleRole=AccessibleRole.ScrollBar;}
        Rectangle ThumbBounds {
            get {int h=Math.Min(Height,Math.Max(30,(int)((long)Height*viewport.ClientSize.Height/Math.Max(1,viewport.Content.Height))));
                int y=viewport.MaxOffset==0?0:(int)((long)(Height-h)*viewport.ScrollOffset/viewport.MaxOffset);return new Rectangle(hot||dragging?1:3,y,hot||dragging?7:5,h);}
        }
        protected override void OnPaint(PaintEventArgs e) {
            base.OnPaint(e);e.Graphics.SmoothingMode=SmoothingMode.AntiAlias;
            var r=ThumbBounds;int d=r.Width;
            using(var path=new GraphicsPath())using(var brush=new SolidBrush(hot||dragging?Color.FromArgb(139,161,190):Color.FromArgb(193,207,226))){
                path.AddArc(r.X,r.Y,d,d,180,180);path.AddArc(r.X,r.Bottom-d,d,d,0,180);path.CloseFigure();e.Graphics.FillPath(brush,path);}
        }
        protected override void OnMouseEnter(EventArgs e){base.OnMouseEnter(e);hot=true;Invalidate();}
        protected override void OnMouseLeave(EventArgs e){base.OnMouseLeave(e);hot=false;Invalidate();}
        protected override void OnMouseDown(MouseEventArgs e) {
            base.OnMouseDown(e);if(e.Button!=MouseButtons.Left)return;
            var r=ThumbBounds;if(!r.Contains(e.Location)){viewport.ScrollTo(viewport.ScrollOffset+(e.Y<r.Top?-1:1)*(viewport.ClientSize.Height-40));return;}
            dragging=true;Capture=true;dragY=e.Y;dragOffset=viewport.ScrollOffset;Invalidate();
        }
        protected override void OnMouseMove(MouseEventArgs e){base.OnMouseMove(e);if(dragging){int travel=Math.Max(1,Height-ThumbBounds.Height);viewport.ScrollTo(dragOffset+(int)((long)(e.Y-dragY)*viewport.MaxOffset/travel));}}
        protected override void OnMouseUp(MouseEventArgs e){base.OnMouseUp(e);dragging=false;Capture=false;Invalidate();}
        protected override void OnMouseCaptureChanged(EventArgs e){base.OnMouseCaptureChanged(e);if(!Capture){dragging=false;Invalidate();}}
    }
}

public sealed class ChannelPanel : Form {
    [DllImport("user32.dll")] static extern bool IsWindow(IntPtr handle);
    [DllImport("user32.dll")] static extern bool IsWindowVisible(IntPtr handle);
    [DllImport("user32.dll")] static extern bool IsIconic(IntPtr handle);
    [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr handle, out uint pid);
    [DllImport("user32.dll")] static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr handle, out RECT rectangle);
    [DllImport("user32.dll")] static extern bool SetWindowPos(IntPtr h, IntPtr after, int x, int y, int width, int height, uint flags);
    [DllImport("user32.dll", EntryPoint="SetWindowLongPtrW")] static extern IntPtr SetWindowLongPtr(IntPtr h, int index, IntPtr value);
    [DllImport("user32.dll")] static extern uint GetDpiForWindow(IntPtr handle);
    [DllImport("user32.dll")] static extern bool SetProcessDpiAwarenessContext(IntPtr context);
    [StructLayout(LayoutKind.Sequential)] struct RECT {public int Left,Top,Right,Bottom;}
    readonly IntPtr owner; readonly uint ownerPid; readonly bool preview;
    readonly ChannelViewport viewport = new ChannelViewport();
    FlowLayoutPanel content {get{return viewport.Content;}}
    readonly JavaScriptSerializer json = new JavaScriptSerializer { MaxJsonLength=512*1024, RecursionLimit=32 };
    readonly System.Windows.Forms.Timer follow = new System.Windows.Forms.Timer();
    PanelView model; string selected; int generation; bool dismissed; bool allowVisible;
    readonly Color ink=Color.FromArgb(28,44,71), muted=Color.FromArgb(98,114,137), blue=Color.FromArgb(48,114,232);
    protected override bool ShowWithoutActivation {get {return true;}}
    // WinForms creates the native handle before the Load event.  Hiding from
    // Load alone can expose a one-frame rectangle during process startup.
    // Keep the form hidden until a visible routing state has been rendered.
    protected override CreateParams CreateParams {
        get {var parameters=base.CreateParams;if(!allowVisible)parameters.Style&=~0x10000000;return parameters;}
    }
    protected override void SetVisibleCore(bool value) {base.SetVisibleCore(value&&allowVisible);}

    ChannelPanel(IntPtr parent, uint pid, bool isPreview) {
        owner=parent;ownerPid=pid;preview=isPreview;allowVisible=isPreview;
        Text="会话通道";FormBorderStyle=FormBorderStyle.FixedToolWindow;ShowInTaskbar=false;TopMost=false;
        StartPosition=FormStartPosition.Manual;AutoScaleMode=AutoScaleMode.Dpi;
        BackColor=Color.FromArgb(240,245,252);ForeColor=ink;Font=new Font("Microsoft YaHei UI",9);
        ClientSize=new Size(350,690);MinimumSize=new Size(300,360);MaximizeBox=false;MinimizeBox=false;
        viewport.Dock=DockStyle.Fill;Controls.Add(viewport);
        follow.Interval=250;follow.Tick+=delegate {FollowOwner();};follow.Start();
        FormClosing+=delegate(object sender,FormClosingEventArgs e){if(e.CloseReason==CloseReason.UserClosing){e.Cancel=true;dismissed=true;Hide();Send("dismiss",null);}};
    }
    protected override bool ProcessCmdKey(ref Message message,Keys key) {if(viewport.ScrollKey(key))return true;return base.ProcessCmdKey(ref message,key);}
    void Send(string action,string channel) {
        Console.Out.WriteLine(json.Serialize(new {action=action,channel=channel,intent=generation}));Console.Out.Flush();
    }
    Label Label(string value,int size,bool bold,int width) {
        var label=new Label {Text=value??"",AutoSize=true,MaximumSize=new Size(width,0),Font=new Font("Microsoft YaHei UI",size,bold?FontStyle.Bold:FontStyle.Regular),ForeColor=bold?ink:muted,Margin=new Padding(0,0,0,8)};
        label.Disposed+=delegate {label.Font.Dispose();};return label;
    }
    Control Html(string source,int width) {
        var runs=new List<RichRun>(); bool newline=true;
        source=Regex.Replace(source??"",@"<(script|style|iframe|object)\b[^>]*>.*?</\1>","",RegexOptions.IgnoreCase|RegexOptions.Singleline);
        var colors=new Stack<Color>();var backgrounds=new Stack<Color>();var weights=new Stack<FontStyle>();
        Color color=muted,background=Color.White;FontStyle weight=FontStyle.Regular;
        foreach(Match part in Regex.Matches(source,@"<[^>]*>|[^<]+")) {
            string value=part.Value;
            if(value.StartsWith("<")) {
                string tag=value.ToLowerInvariant();
                if(Regex.IsMatch(tag,@"^</?(p|li|ul|ol)\b")||Regex.IsMatch(tag,@"^<br\b")){if(!newline){runs.Add(new RichRun{Text="\n",Color=color,Background=background,Style=weight});newline=true;}if(tag.StartsWith("<li")){runs.Add(new RichRun{Text="• ",Color=color,Background=background,Style=weight});newline=false;}}
                if(Regex.IsMatch(tag,@"^<(strong|em|span|mark)\b")) {
                    colors.Push(color);backgrounds.Push(background);weights.Push(weight);
                    if(tag.StartsWith("<strong"))weight|=FontStyle.Bold;if(tag.StartsWith("<em"))weight|=FontStyle.Italic;if(tag.StartsWith("<mark"))background=Color.FromArgb(255,238,169);
                    var match=Regex.Match(value,@"(?:^|[;""'\s])color\s*:\s*([#a-zA-Z0-9]+)",RegexOptions.IgnoreCase);
                    if(match.Success)try {color=ColorTranslator.FromHtml(match.Groups[1].Value);} catch {}
                    match=Regex.Match(value,@"background-color\s*:\s*([#a-zA-Z0-9]+)",RegexOptions.IgnoreCase);
                    if(match.Success)try {background=ColorTranslator.FromHtml(match.Groups[1].Value);} catch {}
                }
                if(Regex.IsMatch(tag,@"^</(strong|em|span|mark)\b")&&colors.Count>0){color=colors.Pop();background=backgrounds.Pop();weight=weights.Pop();}
                continue;
            }
            value=System.Net.WebUtility.HtmlDecode(value);
            runs.Add(new RichRun{Text=value,Color=color,Background=background,Style=weight});newline=value.EndsWith("\n");
        }
        return new RichFlow(runs,width,Font);
    }
    void Render(PanelView next) {
        if(next==null||next.Intent<generation)return;
        if(model==null||next.Intent!=generation){dismissed=false;selected=next.Selected;}
        else if(next.Selected!=null&&next.Selected!=model.Selected)selected=next.Selected;
        generation=next.Intent;model=next;
        int scroll=viewport.ScrollOffset;
        content.SuspendLayout();foreach(Control c in new List<Control>(ControlsOf(content)))c.Dispose();
        int width=ClientSize.Width-50;
        content.Controls.Add(Label("会话通道",19,true,width));
        content.Controls.Add(Label((next.Level??"")+"  ·  "+(next.Status??"正在查询"),10,true,width));
        content.Controls.Add(Label("当前会话  "+(next.Session??""),8,false,width));
        var budget=new FlowLayoutPanel {Width=width,AutoSize=true,FlowDirection=FlowDirection.TopDown,WrapContents=false,BackColor=Color.FromArgb(225,235,253),Padding=new Padding(12),Margin=new Padding(0,4,0,12)};
        budget.Controls.Add(Label(next.Budget,10,true,width-24));if(!String.IsNullOrEmpty(next.NextSlot))budget.Controls.Add(Label(next.NextSlot,8,false,width-24));content.Controls.Add(budget);
        if(next.Channels!=null)foreach(var channel in next.Channels) {
            var card=new FlowLayoutPanel {Width=width,MinimumSize=new Size(width,0),MaximumSize=new Size(width,0),AutoSize=true,FlowDirection=FlowDirection.TopDown,WrapContents=false,BackColor=Color.White,Padding=new Padding(12),Margin=new Padding(0,0,0,10)};
            var radio=new RadioButton {Text=channel.Name??channel.Id,Checked=channel.Id==selected,Enabled=next.CanChoose&&!next.Busy&&channel.Selectable,AutoSize=true,Font=new Font(Font,FontStyle.Bold)};
            radio.Disposed+=delegate {radio.Font.Dispose();};
            string id=channel.Id;radio.Click+=delegate {selected=id;Render(model);};card.Controls.Add(radio);
            card.Controls.Add(Label(channel.Count,9,true,width-24));card.Controls.Add(Label(channel.Capacity,8,false,width-24));
            if(channel.Utilization>=0){var meter=new Panel {Width=width-24,Height=5,BackColor=Color.FromArgb(235,239,246),Margin=new Padding(0,0,0,8)};meter.Controls.Add(new Panel{Dock=DockStyle.Left,Width=(int)(Math.Min(1,channel.Utilization)*(width-24)),BackColor=channel.Utilization>=1?Color.DarkOrange:blue});card.Controls.Add(meter);}
            if(!String.IsNullOrEmpty(channel.Reason))card.Controls.Add(Label(channel.Reason,8,false,width-24));
            if(!String.IsNullOrWhiteSpace(channel.DescriptionHtml))card.Controls.Add(Html(channel.DescriptionHtml,width-24));content.Controls.Add(card);
        }
        if(!String.IsNullOrEmpty(next.Error))content.Controls.Add(Label(next.Error,9,true,width));
        var enter=new Button {Text=next.Busy?"正在确认…":next.CanChoose?"进入所选通道":"刷新会话位置",Width=width,Height=38,BackColor=blue,ForeColor=Color.White,FlatStyle=FlatStyle.Flat,Enabled=!next.Busy&&(!next.CanChoose||!String.IsNullOrEmpty(selected)),Margin=new Padding(0,2,0,10)};
        enter.Click+=delegate {Send(next.CanChoose?"choose":"retry",next.CanChoose?selected:null);};content.Controls.Add(enter);
        content.Controls.Add(Label("容量变化时会尝试较低通道，以服务器确认结果为准。",8,false,width));
        if(!String.IsNullOrWhiteSpace(next.NoticeHtml)) {
            var notice=new FlowLayoutPanel{Width=width,AutoSize=true,FlowDirection=FlowDirection.TopDown,WrapContents=false,BackColor=Color.White,Padding=new Padding(12)};
            notice.Controls.Add(Label(next.NoticeTitle,10,true,width-24));
            if(!String.IsNullOrEmpty(next.IllustrationPng))try {
                byte[] bytes=Convert.FromBase64String(next.IllustrationPng);
                if(bytes.Length<=2*1024*1024)using(var stream=new MemoryStream(bytes))using(var loaded=Image.FromStream(stream))if(loaded.Width<=2048&&loaded.Height<=2048){
                    var picture=new PictureBox {Width=width-24,Height=Math.Min(150,(width-24)*loaded.Height/loaded.Width),SizeMode=PictureBoxSizeMode.Zoom,Image=new Bitmap(loaded)};
                    picture.Disposed+=delegate {picture.Image.Dispose();};notice.Controls.Add(picture);
                }
            }catch {}
            notice.Controls.Add(Html(next.NoticeHtml,width-24));content.Controls.Add(notice);
        }
        content.ResumeLayout(true);viewport.ScrollTo(scroll);viewport.RefreshScroll();FollowOwner();
    }
    static IEnumerable<Control> ControlsOf(Control c){foreach(Control child in c.Controls)yield return child;}
    static IEnumerable<Control> Descendants(Control control){foreach(Control child in control.Controls){yield return child;foreach(Control nested in Descendants(child))yield return nested;}}
    void VerifyInteraction() {
        if(viewport.MaxOffset<=0||content.AutoScroll||viewport.AutoScroll)throw new InvalidDataException("custom scrolling is not active");
        viewport.ScrollKey(Keys.End);if(viewport.ScrollOffset!=viewport.MaxOffset)throw new InvalidDataException("end did not reach notice");
        int end=viewport.ScrollOffset;Render(model);if(viewport.ScrollOffset!=end)throw new InvalidDataException("refresh lost scroll position");
        viewport.ScrollKey(Keys.Home);if(viewport.ScrollOffset!=0)throw new InvalidDataException("home did not restore top");
        viewport.ScrollKey(Keys.PageDown);if(viewport.ScrollOffset<=0)throw new InvalidDataException("page down did not move");
        viewport.ScrollKey(Keys.PageUp);if(viewport.ScrollOffset!=0)throw new InvalidDataException("page up did not restore top");
        RadioButton choice=null;foreach(Control child in Descendants(content)){var radio=child as RadioButton;if(radio!=null&&radio.Text.Contains("VIP1")){choice=radio;break;}}
        if(choice==null||!choice.Enabled)throw new InvalidDataException("selectable VIP1 missing");
        choice.PerformClick();if(selected!="vip1")throw new InvalidDataException("radio did not select VIP1");
        foreach(Control child in content.Controls){var button=child as Button;if(button!=null){button.PerformClick();break;}}
        viewport.ScrollTo(Int32.MaxValue);if(viewport.ScrollOffset!=viewport.MaxOffset)throw new InvalidDataException("scroll exceeded bottom");
        viewport.ScrollTo(Int32.MinValue);if(viewport.ScrollOffset!=0)throw new InvalidDataException("scroll exceeded top");
        Console.Out.WriteLine("channel-panel-interaction/v1:passed");Console.Out.Flush();
    }
    void FollowOwner() {
        if(preview)return;
        uint actual;GetWindowThreadProcessId(owner,out actual);
        if(!IsWindow(owner)||actual!=ownerPid){Application.Exit();return;}
        if(model==null||!model.Visible||dismissed||!IsWindowVisible(owner)||IsIconic(owner)){Hide();return;}
        uint active;GetWindowThreadProcessId(GetForegroundWindow(),out active);
        if(active!=ownerPid&&active!=(uint)System.Diagnostics.Process.GetCurrentProcess().Id){Hide();return;}
        RECT r;if(!GetWindowRect(owner,out r))return;
        double scale=1;try{scale=GetDpiForWindow(owner)/96.0;}catch{}
        var area=Screen.FromHandle(owner).WorkingArea;int width=(int)(350*scale),height=Math.Min((int)(720*scale),area.Height-24);
        int x=Math.Max(area.Left,Math.Min(r.Right+(int)(10*scale),area.Right-width));int y=Math.Max(area.Top,Math.Min(r.Top+(r.Bottom-r.Top-height)/2,area.Bottom-height));
        allowVisible=true;if(!Visible)Show();SetWindowLongPtr(Handle,-8,owner);SetWindowPos(Handle,IntPtr.Zero,x,y,width,height,0x0014);
    }
    static string ReadBoundedLine(TextReader reader){var result=new System.Text.StringBuilder();int value;while((value=reader.Read())!=-1){if(value=='\n')return result.ToString();if(result.Length>=512*1024)throw new InvalidDataException("panel frame too large");result.Append((char)value);}return result.Length==0?null:result.ToString();}
    [STAThread] public static int Main(string[] args) {
        try {SetProcessDpiAwarenessContext(new IntPtr(-4));}catch{}
        Application.EnableVisualStyles();Application.SetCompatibleTextRenderingDefault(false);
        if(args.Length==1&&args[0]=="--self-test"){Console.WriteLine("channel-panel/v1");return 0;}
        if(args.Length==1&&args[0]=="--official-update-self-test"){OfficialCodexUpdatePanel.RunSelfTest();return 0;}
        if(args.Length==5&&args[0]=="--official-codex-update") {
            long launchedAt;
            if(!Regex.IsMatch(args[3],@"^[a-f0-9-]{20,80}$",RegexOptions.IgnoreCase)||!Int64.TryParse(args[4],out launchedAt))return 2;
            string state=Path.GetFullPath(args[1]),root=Path.GetFullPath(args[2]);
            string relative=state.StartsWith(root.TrimEnd(Path.DirectorySeparatorChar)+Path.DirectorySeparatorChar,StringComparison.OrdinalIgnoreCase)?state.Substring(root.TrimEnd(Path.DirectorySeparatorChar).Length+1):"";
            if(String.IsNullOrEmpty(relative)||relative.IndexOf(Path.DirectorySeparatorChar)>=0||relative.IndexOf(Path.AltDirectorySeparatorChar)>=0)return 2;
            Application.Run(new OfficialCodexUpdatePanel(state,root,args[3],launchedAt));return 0;
        }
        bool interaction=args.Length==2&&args[0]=="--interaction-test";
        bool preview=interaction||args.Length==3&&args[0]=="--render-test";
        long hwnd=0;uint pid=0;
        if(!preview&&(args.Length!=2||!Int64.TryParse(args[0],out hwnd)||!UInt32.TryParse(args[1],out pid)||hwnd==0))return 2;
        var form=new ChannelPanel(new IntPtr(hwnd),pid,preview);
        if(preview){int result=0;form.Load+=delegate {try{form.Render(form.json.Deserialize<PanelView>(File.ReadAllText(args[1])));if(interaction)form.VerifyInteraction();else using(var bitmap=new Bitmap(form.Width,form.Height)){using(var graphics=form.CreateGraphics())bitmap.SetResolution(graphics.DpiX,graphics.DpiY);form.DrawToBitmap(bitmap,form.ClientRectangle);bitmap.Save(args[2]);}}catch(Exception error){Console.Error.WriteLine(error.Message);result=1;}form.BeginInvoke((Action)(()=>Application.Exit()));};Application.Run(form);return result;}
        form.Load+=delegate {form.Hide();};
        var thread=new Thread(()=>{try{string line;while((line=ReadBoundedLine(Console.In))!=null){var next=form.json.Deserialize<PanelView>(line);form.BeginInvoke((Action)(()=>form.Render(next)));}}catch{}finally{try{form.BeginInvoke((Action)(()=>Application.Exit()));}catch{}}});thread.IsBackground=true;
        form.Shown+=delegate {thread.Start();};Application.Run(form);return 0;
    }
}
