# lldb runs this in a program that it has just attached to: it loads hotcraft's
# agent there, on a thread that can do it safely.
import json
import os
import sys
import time

import lldb

# Code that takes the locks that loading a library needs too.
LOCKS = ("libsystem_malloc.dylib", "dyld", "libdyld.dylib")


def module(frame):
    return frame.GetModule().GetFileSpec().GetFilename()


def ready(thread, program):
    """Whether a thread waits for the system or runs the program's own code,
    and nothing on its stack was interrupted while it held a lock."""
    frames = [f for f in thread.frames if not f.IsInlined()]
    if not frames or module(frames[0]) not in (program, "libsystem_kernel.dylib"):
        return False
    if module(frames[-1]) == "dyld":
        frames.pop()  # it called main
    return not any(module(f) in LOCKS or f.GetFunctionName() == "_sigtramp" or not f.IsValid() for f in frames)


def call(frame, function, arguments):
    """Calls a function in the program. Returns its result, and why it failed, if it did.
    It ends in a trap: lldb would have it return to the start of main, and doesn't always stop it there."""
    options = lldb.SBExpressionOptions()
    options.SetLanguage(lldb.eLanguageTypeC)
    options.SetIgnoreBreakpoints(True)
    options.SetUnwindOnError(True)
    options.SetStopOthers(True)  # macOS can lose a signal that a thread gets meanwhile
    options.SetTryAllThreads(True)
    options.SetOneThreadTimeoutInMicroSeconds(1000000)
    options.SetTimeoutInMicroSeconds(20000000)
    process, error = frame.GetThread().GetProcess(), lldb.SBError()
    at = process.AllocateMemory(16, lldb.ePermissionsReadable | lldb.ePermissionsWritable, error)
    if error.Fail():
        return 0, str(error)
    process.WriteMemory(at, bytes(16), error)
    code = "volatile long *at = (long *)%d; at[1] = (long)(%s)(%s); at[0] = 1; for (;;) __builtin_debugtrap();"
    result = frame.EvaluateExpression(code % (at, function, arguments), options)
    done = process.ReadUnsignedFromMemory(at, 8, error) == 1
    value = process.ReadUnsignedFromMemory(at + 8, 8, error) if done else 0
    process.DeallocateMemory(at)
    return value, "" if done else str(result.GetError())


def notes(target):
    """What each hcc has left in the program about itself."""
    for found in target.FindSymbols("hotcraft_note"):
        at = found.GetSymbol().GetStartAddress().GetLoadAddress(target)
        text = target.GetProcess().ReadCStringFromMemory(at, 4096, lldb.SBError())
        if text.startswith("hotcraft was here:{"):
            yield text


def idle(target, lib):
    """Where a copy of the agent that is there already connects, if it's the
    same and no hcc has used it to change anything, or 0."""
    for found in target.FindSymbols("hotcraft_idle"):
        if found.GetModule().GetFileSpec().GetFilename() != os.path.basename(lib):
            continue
        at = found.GetSymbol().GetStartAddress().GetLoadAddress(target)
        if target.GetProcess().ReadUnsignedFromMemory(at, 4, lldb.SBError()) == 1:
            connect = found.GetModule().FindSymbol("hotcraft_connect")
            return connect.GetStartAddress().GetLoadAddress(target)
    return 0


def load(debugger):
    target = debugger.GetSelectedTarget()
    process = target.GetProcess()
    program = target.GetExecutable().GetFilename()
    if not process.IsValid() or process.GetState() != lldb.eStateStopped:
        return None
    left = [json.loads(n.partition(":")[2]) for n in notes(target)]
    print("".join("\n" + n for n in notes(target)))
    end = time.time() + 10
    while True:
        if any(t.GetName() == "hotcraft" for t in process.threads):
            return "edited"
        if any(n["Patched"] or n["More"] or n["Counting"] for n in left):
            return "patched"
        if not os.environ["HOTCRAFT_ATTACH_LIB"]:
            return None
        thread = next((t for t in process.threads if ready(t, program)), None)
        if thread:
            break
        if time.time() > end:
            return "found no moment when the program could safely load the agent"
        debugger.SetAsync(True)
        process.Continue()
        time.sleep(0.005)
        process.Stop()
        debugger.SetAsync(False)
    if sys.platform == "darwin":  # a signal to any thread would interrupt the calls
        signals = process.GetUnixSignals()
        for i in range(signals.GetNumSignals()):
            signals.SetShouldStop(signals.GetSignalAtIndex(i), False)
        # lldb's own, which can still come. The program must not get it.
        signals.SetShouldSuppress(signals.GetSignalNumberFromName("SIGSTOP"), True)
    frame = thread.GetFrameAtIndex(0)
    lib = os.environ["HOTCRAFT_ATTACH_LIB"]
    connect = idle(target, lib)
    if not connect:
        handle, why = call(frame, "(void *(*)(const char *, int))dlopen", '"%s", 2' % lib)
        if not handle:
            said, _ = call(frame, "(const char *(*)(void))dlerror", "")
            return "the program can't load the agent: %s" % (why or process.ReadCStringFromMemory(said, 4096, lldb.SBError()))
        connect, _ = call(frame, "(void *(*)(void *, const char *))dlsym", '(void *)%d, "hotcraft_connect"' % handle)
    sock = os.environ["HOTCRAFT_ATTACH_SOCKET"]
    result, why = call(frame, "(int (*)(const char *))%d" % connect, '"%s"' % sock)
    if why or result:
        return "the agent can't reach hcc: %s" % (why or "it doesn't connect")
    return "loaded"


def stopped_by(process, number, after):
    """Whether a signal has stopped the program since the stop with that number.
    After a call, lldb shows again what had stopped the program before it."""
    return process.GetState() == lldb.eStateStopped and process.GetStopID() > after and any(
        t.GetStopReason() == lldb.eStopReasonSignal and t.GetStopReasonDataAtIndex(0) == number for t in process.threads
    )


def halt(debugger, process):
    """Stops the program with a signal. Otherwise debugserver does that itself to
    detach. If another signal comes meanwhile, it fails, and macOS kills the
    program. So only the thread that gets the signal, the first, runs for it."""
    signals = process.GetUnixSignals()
    stop = signals.GetSignalNumberFromName("SIGSTOP")
    signals.SetShouldStop(stop, True)
    for t in process.threads[1:]:
        t.Suspend()
    last = process.GetStopID()
    os.kill(process.GetProcessID(), stop)
    debugger.SetAsync(True)
    process.Continue()
    end = time.time() + 10
    while time.time() < end and not stopped_by(process, stop, last):
        time.sleep(0.001)
    if process.GetState() == lldb.eStateRunning:  # another thread has to take it
        process.Stop()
    debugger.SetAsync(False)
    for t in process.threads:
        t.Resume()
    for _ in range(20):
        if process.GetState() != lldb.eStateStopped or stopped_by(process, stop, last):
            break
        process.Continue()
    return stopped_by(process, stop, last)


said = load(lldb.debugger)
process = lldb.debugger.GetSelectedTarget().GetProcess()
if sys.platform == "darwin" and process.GetState() == lldb.eStateStopped:
    if not halt(lldb.debugger, process):
        print("\nhotcraft's stop is late", flush=True)
process.Detach()
if said:
    print("\nhotcraft: " + " ".join(said.split()), flush=True)
