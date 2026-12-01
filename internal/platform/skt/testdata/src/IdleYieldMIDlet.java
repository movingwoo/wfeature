import javax.microedition.midlet.MIDlet;
import javax.microedition.lcdui.Canvas;
import javax.microedition.lcdui.Display;
import javax.microedition.lcdui.Graphics;

public final class IdleYieldMIDlet extends MIDlet {
    public static int starts;
    protected void startApp() {
        starts++;
        Screen screen = new Screen();
        Display.getDisplay(this).setCurrent(screen);
        new Thread(screen).start();
    }
    protected void pauseApp() {}
    protected void destroyApp(boolean unconditional) {}

    static final class Screen extends Canvas implements Runnable {
        private int key = 0;
        private int colour = 0x123456;
        protected void keyPressed(int code) { key = code; }
        public void run() {
            while (key == 0) Thread.yield();
            colour = 0x987600 | (key & 255);
            repaint();
        }
        protected void paint(Graphics graphics) {
            graphics.setColor(colour);
            graphics.fillRect(0, 0, getWidth(), getHeight());
        }
    }
}
