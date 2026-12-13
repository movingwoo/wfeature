import java.io.ByteArrayInputStream;
import java.io.DataInputStream;
import java.io.EOFException;
import java.io.IOException;
import javax.microedition.midlet.MIDlet;

/**
 * Runs the core-library and interpreter contracts the 2026-10-16 source review
 * corrected through a MIDlet JAR, the way a title reaches them. Each check sets
 * one bit so a single int reports which contract held.
 */
public final class JVMContractsMIDlet extends MIDlet {
    private static int flags;
    private static String failure = "";

    /** An interface whose constant is an array, built by its initializer. */
    interface Table {
        int[] VALUES = {7, 8, 9};
    }

    /** Reads the interface's array through the class that implements it. */
    static final class Reader implements Table {
        static int first() {
            return VALUES[0];
        }
    }

    /** A synchronized method whose string concatenation calls its own synchronized toString. */
    static final class Locked {
        synchronized String describe() {
            return "x" + this;
        }

        public synchronized String toString() {
            return "y";
        }
    }

    /** A static synchronized method that notifies through its class literal. */
    static final class ClassLocked {
        static synchronized boolean notifyThroughLiteral() {
            ClassLocked.class.notifyAll();
            return true;
        }
    }

    private static int defaultedMarks;

    static int markDefaulted() {
        return ++defaultedMarks;
    }

    /** An interface with a default method and an initializer of its own. */
    interface Defaulted {
        int MARK = JVMContractsMIDlet.markDefaulted();

        default int value() {
            return 1;
        }
    }

    /** Initializing this class initializes Defaulted. */
    static final class Implementing implements Defaulted {
        static int touch() {
            return 0;
        }
    }

    protected void startApp() {
    }

    protected void pauseApp() {
    }

    protected void destroyApp(boolean unconditional) {
    }

    public static String failure() {
        return failure;
    }

    static class Counter {
        int value;
    }

    static final class Child extends Counter {
        int next(int delta) {
            value += delta;
            return value;
        }
    }

    // The child writes an inherited field while the parent reads it. Keep
    // both instances live to catch accidental caching of the field value.
    public static int fieldLoop() {
        Child left = new Child();
        Child right = new Child();
        Counter a = left;
        Counter b = right;
        for (int i = 0; i < 4096; i++) {
            switch (i & 3) {
                case 0: left.next(1); break;
                case 1: right.next(2); break;
                case 2: left.next(3); break;
                default: right.next(4); break;
            }
        }
        return a.value * 10 + b.value;
    }

    // A burst of guest collection requests can occur inside one input event.
    public static int collectionRequests() {
        Runtime runtime = Runtime.getRuntime();
        int result = 0;
        for (int key = -2; key <= 8; key++) {
            switch (key) {
                case -1: runtime.gc(); result += 2; break;
                case 0: System.gc(); result += 3; break;
                case 1: runtime.gc(); result += 5; break;
                case 2: System.gc(); result += 7; break;
                default: System.gc(); result++;
            }
        }
        return result;
    }

    private static void check(int bit, boolean ok, String name) {
        if (ok) {
            flags |= 1 << bit;
        } else if (failure.length() == 0) {
            failure = name;
        }
    }

    public static int run() {
        flags = 0;
        failure = "";

        // An interface's initializer runs before its array is read through an
        // implementing class.
        try {
            check(0, Reader.first() == 7, "interface static");
        } catch (RuntimeException e) {
            check(0, false, "interface static: " + e);
        }

        // String concatenation inside a synchronized method may call a
        // synchronized toString on the same object.
        check(1, "xy".equals(new Locked().describe()), "synchronized toString");

        // End of a data stream is an EOFException.
        try {
            new DataInputStream(new ByteArrayInputStream(new byte[] {1})).readInt();
            check(2, false, "readInt past the end returned");
        } catch (EOFException e) {
            check(2, true, "");
        } catch (IOException e) {
            check(2, false, "readInt past the end: " + e);
        }

        // Integer parsing takes no plus sign and no surrounding spaces.
        boolean strict = false;
        try {
            Integer.parseInt("+1");
        } catch (NumberFormatException e) {
            try {
                Byte.parseByte(" 1");
            } catch (NumberFormatException again) {
                strict = true;
            }
        }
        check(3, strict, "lenient number parsing");

        // An empty message stays empty.
        String message = new Exception("").getMessage();
        check(4, message != null && message.length() == 0, "empty exception message");

        // A null String argument is a catchable NullPointerException.
        boolean thrown = false;
        try {
            "abc".indexOf((String) null);
        } catch (NullPointerException e) {
            thrown = true;
        }
        check(5, thrown && !"abc".equalsIgnoreCase(null), "null String argument");

        // A class has one Class object.
        Object one = new Locked();
        Object two = new Locked();
        check(6, one.getClass() == two.getClass() && one.getClass() == Locked.class, "canonical Class");

        // wait(0, n) with n > 0 is a timed wait, not a wait for ever.
        Object lock = new Object();
        try {
            synchronized (lock) {
                lock.wait(0, 1);
            }
            check(7, true, "");
        } catch (InterruptedException e) {
            check(7, false, "wait(0, 1): " + e);
        }

        // A static synchronized method holds the lock its class literal names.
        try {
            check(8, ClassLocked.notifyThroughLiteral(), "static synchronized lock");
        } catch (IllegalMonitorStateException e) {
            check(8, false, "static synchronized lock: " + e);
        }

        // Initializing a class initializes a superinterface that declares a
        // default method.
        Implementing.touch();
        check(9, defaultedMarks == 1, "default-method interface initialization");

        // An allocation past the heap budget is an OutOfMemoryError the
        // MIDlet catches, and the next allocation succeeds.
        try {
            int[] huge = new int[12000000];
            check(10, false, "heap budget: allocated " + huge.length);
        } catch (OutOfMemoryError e) {
            check(10, new int[16].length == 16, "heap budget recovery");
        }
        return flags;
    }
}
