public final class YieldWorker extends Thread {
    public int gate, completed;
    public final int[] slots = new int[1];

    public YieldWorker() { gate = 0; }

    public void run() {
        while (gate == 0 && slots[0] == 0) Thread.yield();
        completed = gate + slots[0];
    }
}
