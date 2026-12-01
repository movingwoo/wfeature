import javax.microedition.rms.RecordListener;
import javax.microedition.rms.RecordStore;
import javax.microedition.rms.RecordStoreException;

// The write calls the listener through the runtime's native RMS implementation.
public final class JoiningRecordWriter extends Thread implements RecordListener {
    private static Thread target;
    private static volatile int stage;

    public static Thread begin() {
        target = new JoiningRecordWriter();
        target.start();
        new JoiningRecordWriter().start();
        return target;
    }

    public void run() {
        if (this == target) {
            try { Thread.sleep(60000); } catch (InterruptedException done) {}
            return;
        }
        try {
            RecordStore store = RecordStore.openRecordStore("join", true);
            store.addRecordListener(this);
            store.addRecord(new byte[] { 1 }, 0, 1);
            store.closeRecordStore();
        } catch (RecordStoreException failure) {
            stage = -1;
        }
    }

    public void recordAdded(RecordStore store, int id) {
        stage = 1;
        try {
            target.join();
            stage = 2;
        } catch (InterruptedException failure) {
            stage = -2;
        }
    }

    public void recordChanged(RecordStore store, int id) {}
    public void recordDeleted(RecordStore store, int id) {}
    public static int stage() { return stage; }
}
