# Runs a notebook's cells in one Python, for Alcove. Requests come as JSON
# lines on the standard input it was started with, events go back as JSON lines
# on its standard output; both are moved aside so that cells, and the programs
# they start, print into pipes this reads.
import ast, base64, builtins, codecs, io, json, linecache, os, queue, re, signal
import subprocess, sys, threading, traceback, types, uuid, warnings

cmds = os.fdopen(os.dup(0), "rb")
wire = os.fdopen(os.dup(1), "wb")
wire_lock = threading.Lock()


def emit(**ev):
    line = json.dumps(ev).encode() + b"\n"
    with wire_lock:
        wire.write(line)
        wire.flush()


null = os.open(os.devnull, os.O_RDONLY)
os.dup2(null, 0)
sys.stdin = open(os.devnull)

MARK = b"\0" + uuid.uuid4().hex.encode() + b"\0"
cell = [0]


def pump(fd, name, seen):
    decode = codecs.getincrementaldecoder("utf-8")("replace").decode
    buf = b""
    while True:
        chunk = os.read(fd, 65536)
        if not chunk:
            return
        buf += chunk
        while True:
            i = buf.find(MARK)
            marked = i >= 0
            if not marked:
                i = len(buf)
                k = buf.rfind(b"\0")
                for at in (k, buf.rfind(b"\0", 0, max(k, 0))):
                    if at >= 0 and MARK.startswith(buf[at:]):
                        i = at
            text = decode(buf[:i])
            if text:
                emit(id=cell[0], type="stream", name=name, text=text)
            if not marked:
                buf = buf[i:]
                break
            buf = buf[i + len(MARK):]
            seen.release()


pipes = []
for fd, name in ((1, "stdout"), (2, "stderr")):
    r, w = os.pipe()
    os.dup2(w, fd)
    os.close(w)
    seen = threading.Semaphore(0)
    threading.Thread(target=pump, args=(r, name, seen), daemon=True).start()
    stream = io.TextIOWrapper(os.fdopen(fd, "wb", 0, closefd=False), encoding="utf-8",
                              errors="replace", newline="\n", write_through=True)
    setattr(sys, name, stream)
    setattr(sys, "__%s__" % name, stream)
    pipes.append((fd, seen))


def settle():
    # What was printed so far goes out before what comes next.
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.flush()
        except Exception:
            pass
    for fd, seen in pipes:
        os.write(fd, MARK)
    for fd, seen in pipes:
        seen.acquire(timeout=5)


MIMES = (("_repr_png_", "image/png"), ("_repr_jpeg_", "image/jpeg"), ("_repr_svg_", "image/svg+xml"),
         ("_repr_html_", "text/html"), ("_repr_markdown_", "text/markdown"), ("_repr_latex_", "text/latex"))


def bundle(obj):
    data = {}
    full = getattr(obj, "_repr_mimebundle_", None)
    if callable(full) and not isinstance(obj, type):
        try:
            got = full()
            data.update(got[0] if isinstance(got, tuple) else got or {})
        except Exception:
            pass
    for method, mime in MIMES:
        f = getattr(obj, method, None)
        if mime in data or not callable(f) or isinstance(obj, type):
            continue
        try:
            v = f()
        except Exception:
            continue
        if isinstance(v, tuple):
            v = v[0]
        if v is not None:
            data[mime] = v
    data.setdefault("text/plain", repr(obj))
    for k, v in data.items():
        if isinstance(v, (bytes, bytearray)):
            data[k] = base64.b64encode(v).decode()
    return data


def show(data, kind="display_data"):
    settle()
    out = {"output_type": kind, "metadata": {}, "data": data}
    if kind == "execute_result":
        out["execution_count"] = count
    emit(id=cell[0], type="output", output=out)


def display(*objs, **_):
    for obj in objs:
        show(bundle(obj))


def figures():
    plt = sys.modules.get("matplotlib.pyplot")
    if plt is None:
        return
    for n in plt.get_fignums():
        png = io.BytesIO()
        fig = plt.figure(n)
        fig.savefig(png, format="png", bbox_inches="tight")
        show({"image/png": base64.b64encode(png.getvalue()).decode(), "text/plain": repr(fig)})
    plt.close("all")


def shell(line):
    subprocess.call(line, shell=True)


def no_input(*_):
    raise RuntimeError("Alcove 里运行的单元不能用 input() 读键盘输入")


def plain(code):
    # The few IPython lines that are common in notebooks.
    def line(m):
        pad, sign, rest = m.group(1), m.group(2), m.group(3)
        if sign == "%":
            if rest.startswith("matplotlib"):
                return pad + "pass"
            if not rest.startswith("pip "):
                return m.group(0)
            rest = '"%s" -m %s' % (sys.executable, rest)
        return pad + "__alcove_shell__(%r)" % rest
    return re.sub(r"(?m)^([ \t]*)([!%])([^%\s].*)$", line, code)


main = types.ModuleType("__main__")
main.__dict__.update(display=display, __alcove_shell__=shell)
sys.modules["__main__"] = main
builtins.input = no_input
warnings.filterwarnings("ignore", message=".*non-interactive.*")
count = 0
loop = None
AWAIT = getattr(ast, "PyCF_ALLOW_TOP_LEVEL_AWAIT", 0)


def run_code(code):
    global loop
    v = eval(code, main.__dict__)
    if AWAIT and code.co_flags & 0x80:
        import asyncio
        if loop is None:
            loop = asyncio.new_event_loop()
            asyncio.set_event_loop(loop)
        v = loop.run_until_complete(v)
    return v


def execute(src):
    name = "<单元 [%d]>" % count
    try:
        tree = ast.parse(src, name)
    except SyntaxError:
        src = plain(src)
        tree = ast.parse(src, name)
    linecache.cache[name] = (len(src), None, src.splitlines(True), name)
    last = None
    if tree.body and isinstance(tree.body[-1], ast.Expr) and not src.rstrip().endswith(";"):
        last = ast.Expression(tree.body.pop().value)
    if tree.body:
        run_code(compile(tree, name, "exec", AWAIT, True))
    if last is not None:
        v = run_code(compile(last, name, "eval", AWAIT, True))
        if v is not None:
            main.__dict__["_"] = v
            show(bundle(v), "execute_result")
    figures()


requests = queue.Queue()
busy = threading.Event()


def listen():
    for line in cmds:
        req = json.loads(line)
        if not req.get("interrupt"):
            requests.put(req)
        elif busy.is_set():
            if os.name == "nt":
                import _thread
                _thread.interrupt_main()
            else:
                signal.pthread_kill(threading.main_thread().ident, signal.SIGINT)
    os._exit(0)


signal.signal(signal.SIGINT, signal.default_int_handler)
threading.Thread(target=listen, daemon=True).start()
emit(type="ready", version=sys.version.split()[0])
while True:
    try:
        req = requests.get()
        count += 1
        cell[0] = req["id"]
        ok = False
        try:
            busy.set()
            try:
                execute(req["code"])
                ok = True
            finally:
                busy.clear()
        except BaseException as e:
            tb = e.__traceback__
            while tb is not None and not tb.tb_frame.f_code.co_filename.startswith("<单元"):
                tb = tb.tb_next
            settle()
            emit(id=cell[0], type="output", output={
                "output_type": "error", "ename": type(e).__name__, "evalue": str(e),
                "traceback": "".join(traceback.format_exception(type(e), e, tb)).rstrip().split("\n")})
        settle()
        emit(id=cell[0], type="done", ok=ok, count=count)
    except KeyboardInterrupt:
        # An interrupt that came as the cell ended.
        emit(id=cell[0], type="done", ok=False, count=count)
